package cast

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// CASTV2, the Google Cast control protocol: TLS to port 8009, every message is a 4-byte
// big-endian length followed by a protobuf CastMessage. Payloads are JSON strings sent on
// namespaces between a source and a destination id ("receiver-0" is the device itself, an app
// gets its own transport id).

const (
	nsConnection = "urn:x-cast:com.google.cast.tp.connection"
	nsHeartbeat  = "urn:x-cast:com.google.cast.tp.heartbeat"
	nsReceiver   = "urn:x-cast:com.google.cast.receiver"
	nsMedia      = "urn:x-cast:com.google.cast.media"

	defaultMediaReceiver = "CC1AD845" // Google's default media receiver app
	senderID             = "sender-pafs"
	receiverID           = "receiver-0"

	maxMessage   = 1 << 20
	pingEvery    = 5 * time.Second
	readTimeout  = 30 * time.Second // the device answers every ping: silence this long = gone
	writeTimeout = 5 * time.Second
	replyTimeout = 10 * time.Second
	loadTimeout  = 40 * time.Second // the device answers a load when it has the first audio: a disk may spin up
)

var (
	errBadMessage = errors.New("cast: malformed message")
	errLost       = errors.New("connection to the device lost")
	errJoined     = errors.New("cast: joined")
)

// castMessage is the part of the protobuf CastMessage pafs uses (payload_type is always STRING).
type castMessage struct {
	source, dest, namespace, payload string
}

// marshal encodes the message by hand: two varint and four string fields do not need a
// protobuf library. protocol_version and payload_type are proto2 "required", so they are
// written even though they are 0.
func (m castMessage) marshal() []byte {
	b := make([]byte, 0, 32+len(m.source)+len(m.dest)+len(m.namespace)+len(m.payload))
	b = appendVarintField(b, 1, 0) // protocol_version = CASTV2_1_0
	b = appendStringField(b, 2, m.source)
	b = appendStringField(b, 3, m.dest)
	b = appendStringField(b, 4, m.namespace)
	b = appendVarintField(b, 5, 0) // payload_type = STRING
	return appendStringField(b, 6, m.payload)
}

func appendVarintField(b []byte, field int, v uint64) []byte {
	b = binary.AppendUvarint(b, uint64(field)<<3)
	return binary.AppendUvarint(b, v)
}

func appendStringField(b []byte, field int, s string) []byte {
	b = binary.AppendUvarint(b, uint64(field)<<3|2)
	b = binary.AppendUvarint(b, uint64(len(s)))
	return append(b, s...)
}

func unmarshalCastMessage(b []byte) (castMessage, error) {
	var m castMessage
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			return m, errBadMessage
		}
		b = b[n:]
		switch key & 7 {
		case 0: // varint
			if _, n = binary.Uvarint(b); n <= 0 {
				return m, errBadMessage
			}
			b = b[n:]
		case 2: // length-delimited
			l, n := binary.Uvarint(b)
			if n <= 0 || l > uint64(len(b)-n) {
				return m, errBadMessage
			}
			v := string(b[n : n+int(l)])
			b = b[n+int(l):]
			switch key >> 3 {
			case 2:
				m.source = v
			case 3:
				m.dest = v
			case 4:
				m.namespace = v
			case 6:
				m.payload = v
			}
		default:
			return m, errBadMessage
		}
	}
	return m, nil
}

func writeFrame(w io.Writer, m castMessage) error {
	msg := m.marshal()
	frame := binary.BigEndian.AppendUint32(make([]byte, 0, 4+len(msg)), uint32(len(msg)))
	_, err := w.Write(append(frame, msg...))
	return err
}

func readFrame(r io.Reader) (castMessage, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return castMessage{}, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n > maxMessage {
		return castMessage{}, fmt.Errorf("cast: message of %d bytes", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return castMessage{}, err
	}
	return unmarshalCastMessage(buf)
}

// conn is one control connection to a device: a read loop, heartbeats, and request/reply
// matching by requestId. Every message except heartbeats also goes to msgs, replies included.
type conn struct {
	c      net.Conn
	wmu    sync.Mutex
	nextID atomic.Int64

	mu    sync.Mutex
	waits map[int64]chan castMessage

	msgs      chan castMessage
	done      chan struct{}
	closeOnce sync.Once
	err       error
}

// dialCast connects to a device. Cast devices present self-signed certificates; verifying
// them would need Google's device authentication, which a sender of plain media does not need.
func dialCast(ctx context.Context, addr string) (*conn, error) {
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 5 * time.Second}, Config: &tls.Config{InsecureSkipVerify: true}}
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	c := newConn(nc)
	if err := c.send(nsConnection, receiverID, map[string]any{"type": "CONNECT"}); err != nil {
		c.close(err)
		return nil, err
	}
	return c, nil
}

func newConn(nc net.Conn) *conn {
	c := &conn{c: nc, waits: map[int64]chan castMessage{}, msgs: make(chan castMessage, 128), done: make(chan struct{})}
	go c.readLoop()
	go c.heartbeat()
	return c
}

func (c *conn) localAddr() net.Addr { return c.c.LocalAddr() }

func (c *conn) close(err error) {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.err = err
		c.mu.Unlock()
		close(c.done)
		c.c.Close()
	})
}

// Err is why the connection ended; it always is an errLost.
func (c *conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		return errLost
	}
	return fmt.Errorf("%w: %v", errLost, c.err)
}

func (c *conn) send(ns, dest string, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.c.SetWriteDeadline(time.Now().Add(writeTimeout))
	if err := writeFrame(c.c, castMessage{source: senderID, dest: dest, namespace: ns, payload: string(payload)}); err != nil {
		c.close(err)
		return c.Err()
	}
	return nil
}

// request sends body with a new requestId and waits for the message that answers it.
func (c *conn) request(ctx context.Context, ns, dest string, body map[string]any) (castMessage, error) {
	return c.requestFor(ctx, ns, dest, body, c.nextID.Add(1), replyTimeout, nil)
}

// requestFor is request with a given id and patience; joined closed ends the waiting with errJoined.
func (c *conn) requestFor(ctx context.Context, ns, dest string, body map[string]any, id int64, wait time.Duration, joined <-chan struct{}) (castMessage, error) {
	body["requestId"] = id
	ch := make(chan castMessage, 1)
	c.mu.Lock()
	c.waits[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.waits, id)
		c.mu.Unlock()
	}()
	if err := c.send(ns, dest, body); err != nil {
		return castMessage{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	select {
	case m := <-ch:
		return m, nil
	case <-joined:
		return castMessage{}, errJoined
	case <-c.done:
		return castMessage{}, c.Err()
	case <-ctx.Done():
		return castMessage{}, fmt.Errorf("cast: no answer to %v: %w", body["type"], ctx.Err())
	}
}

func (c *conn) readLoop() {
	for {
		c.c.SetReadDeadline(time.Now().Add(readTimeout))
		m, err := readFrame(c.c)
		if err != nil {
			c.close(err)
			return
		}
		var h struct {
			Type      string `json:"type"`
			RequestID int64  `json:"requestId"`
		}
		json.Unmarshal([]byte(m.payload), &h)
		if m.namespace == nsHeartbeat {
			if h.Type == "PING" {
				c.send(nsHeartbeat, m.source, map[string]any{"type": "PONG"})
			}
			continue
		}
		if h.RequestID != 0 {
			c.mu.Lock()
			ch := c.waits[h.RequestID]
			c.mu.Unlock()
			if ch != nil {
				select {
				case ch <- m:
				default:
				}
			}
		}
		select {
		case c.msgs <- m:
		default:
			slog.Debug("cast: message dropped, receiver busy", "type", h.Type)
		}
	}
}

func (c *conn) heartbeat() {
	t := time.NewTicker(pingEvery)
	defer t.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-t.C:
			if c.send(nsHeartbeat, receiverID, map[string]any{"type": "PING"}) != nil {
				return
			}
		}
	}
}
