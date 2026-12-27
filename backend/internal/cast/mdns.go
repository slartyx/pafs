package cast

import (
	"context"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/ipv4"
)

// Discovery: one mDNS question for _googlecast._tcp.local on every multicast interface, sent
// from an ordinary UDP port. Responders answer such "one-shot" queries by unicast (RFC 6762
// 5.1), so pafs needs neither port 5353 nor a multicast group membership. Speaker groups
// announce their own service (model "Google Cast Group") and show up like single devices.

const castService = "_googlecast._tcp.local."

var mdnsGroup = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}

func castQuery() ([]byte, error) {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{})
	b.EnableCompression()
	if err := b.StartQuestions(); err != nil {
		return nil, err
	}
	name, err := dnsmessage.NewName(castService)
	if err != nil {
		return nil, err
	}
	if err := b.Question(dnsmessage.Question{Name: name, Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET}); err != nil {
		return nil, err
	}
	return b.Finish()
}

func browseCast(ctx context.Context, wait time.Duration) ([]Device, error) {
	q, err := castQuery()
	if err != nil {
		return nil, err
	}
	c, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if err := sendMulticast(c, q, mdnsGroup, 255); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	res := newMDNSResult()
	buf := make([]byte, 9000)
	for {
		c.SetReadDeadline(deadline)
		n, from, err := c.ReadFrom(buf)
		if err != nil {
			break // deadline
		}
		var src net.IP
		if ua, ok := from.(*net.UDPAddr); ok {
			src = ua.IP
		}
		res.add(buf[:n], src)
	}
	return res.devices(), nil
}

type srvRecord struct {
	target string
	port   uint16
}

type mdnsResult struct {
	instances []string
	srv       map[string]srvRecord
	txt       map[string]map[string]string
	addr      map[string]net.IP // host name -> IPv4
	from      map[string]net.IP // instance -> address the answer came from
}

func newMDNSResult() *mdnsResult {
	return &mdnsResult{srv: map[string]srvRecord{}, txt: map[string]map[string]string{}, addr: map[string]net.IP{}, from: map[string]net.IP{}}
}

// add reads one response; answers and additional records count alike.
func (r *mdnsResult) add(packet []byte, src net.IP) {
	var p dnsmessage.Parser
	if _, err := p.Start(packet); err != nil {
		return
	}
	if err := p.SkipAllQuestions(); err != nil {
		return
	}
	for section := 0; section < 3; section++ {
		for {
			var h dnsmessage.ResourceHeader
			var err error
			switch section {
			case 0:
				h, err = p.AnswerHeader()
			case 1:
				h, err = p.AuthorityHeader()
			default:
				h, err = p.AdditionalHeader()
			}
			if err != nil {
				break // ErrSectionDone or a broken packet
			}
			name := strings.ToLower(h.Name.String())
			switch h.Type {
			case dnsmessage.TypePTR:
				rr, err := p.PTRResource()
				if err != nil {
					return
				}
				if name == castService {
					inst := strings.ToLower(rr.PTR.String())
					if _, ok := r.from[inst]; !ok {
						r.instances = append(r.instances, inst)
					}
					r.from[inst] = src
				}
			case dnsmessage.TypeSRV:
				rr, err := p.SRVResource()
				if err != nil {
					return
				}
				r.srv[name] = srvRecord{target: strings.ToLower(rr.Target.String()), port: rr.Port}
			case dnsmessage.TypeTXT:
				rr, err := p.TXTResource()
				if err != nil {
					return
				}
				kv := map[string]string{}
				for _, s := range rr.TXT {
					if k, v, ok := strings.Cut(s, "="); ok {
						kv[strings.ToLower(k)] = v
					}
				}
				r.txt[name] = kv
			case dnsmessage.TypeA:
				rr, err := p.AResource()
				if err != nil {
					return
				}
				r.addr[name] = net.IP(rr.A[:])
			default:
				var err error
				switch section {
				case 0:
					err = p.SkipAnswer()
				case 1:
					err = p.SkipAuthority()
				default:
					err = p.SkipAdditional()
				}
				if err != nil {
					return
				}
			}
		}
	}
}

// devices joins PTR, SRV, TXT and A records into devices.
func (r *mdnsResult) devices() []Device {
	var list []Device
	for _, inst := range r.instances {
		srv, ok := r.srv[inst]
		if !ok || srv.port == 0 {
			continue
		}
		ip := r.addr[srv.target]
		if ip == nil {
			ip = r.from[inst]
		}
		if ip == nil {
			continue
		}
		txt := r.txt[inst]
		name := txt["fn"]
		if name == "" {
			name, _, _ = strings.Cut(inst, ".")
		}
		id := txt["id"]
		if id == "" {
			id = inst
		}
		kind := "cast"
		if strings.EqualFold(txt["md"], "Google Cast Group") {
			kind = "cast-group"
		}
		list = append(list, Device{
			ID: id, Name: name, Model: txt["md"], Kind: kind,
			addr: net.JoinHostPort(ip.String(), strconv.Itoa(int(srv.port))),
		})
	}
	return list
}

// sendMulticast sends payload to group on every multicast interface (the answers come back to
// c by unicast). Without a usable interface list (containers) it takes the default route.
func sendMulticast(c *net.UDPConn, payload []byte, group *net.UDPAddr, ttl int) error {
	pc := ipv4.NewPacketConn(c)
	pc.SetMulticastTTL(ttl)
	sent := 0
	ifs, _ := net.Interfaces()
	for _, ifi := range ifs {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagMulticast == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		if pc.SetMulticastInterface(&ifi) != nil {
			continue
		}
		if _, err := c.WriteTo(payload, group); err == nil {
			sent++
		}
	}
	if sent == 0 {
		_, err := c.WriteTo(payload, group)
		return err
	}
	return nil
}
