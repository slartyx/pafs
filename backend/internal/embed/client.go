// Package embed connects plain.audio.fs to the embedder service (CLAP): it computes vectors for audio
// excerpts read from the library and for text queries, and stores them with pgvector.
package embed

import (
	"bytes"
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Model is stored with every vector; a different model means the vectors must be recomputed.
// Not laion/larger_clap_music: on the Hugging Face hub its projection layers are untrained (zero
// biases, logit_scale ~0), every text gets the same vector. The music+speech variant is fine.
const Model = "laion/larger_clap_music_and_speech"

// Dim is the size of a CLAP vector (emb_clap.v).
const Dim = 512

type Client struct {
	base string
	http *http.Client

	mu    sync.Mutex
	cache map[string]*list.Element // text query -> vector
	order *list.List
}

type cached struct {
	key string
	vec []float32
}

const textCacheSize = 512

func NewClient(base string) *Client {
	return &Client{
		base:  strings.TrimRight(base, "/"),
		http:  &http.Client{Timeout: 2 * time.Minute},
		cache: map[string]*list.Element{},
		order: list.New(),
	}
}

type Health struct {
	Model   string `json:"model"`
	Dim     int    `json:"dim"`
	Threads int    `json:"threads"`
}

func (c *Client) do(ctx context.Context, path, ctype string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", ctype)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("embedder not reachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		var e struct{ Error string }
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		json.Unmarshal(b, &e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return &Error{Status: resp.StatusCode, Msg: e.Error}
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Error is an answer of the embedder; 4xx means the input (e.g. the audio) was unusable.
type Error struct {
	Status int
	Msg    string

	unusable bool // a 200 whose body is no JSON
}

func (e *Error) Error() string { return fmt.Sprintf("embedder: %s", e.Msg) }

// BadInput: the embedder refused this audio/text; trying again will not help.
func BadInput(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status >= 400 && e.Status < 500
}

func (c *Client) Health(ctx context.Context) (Health, error) {
	var h Health
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/health", nil)
	if err != nil {
		return h, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return h, fmt.Errorf("embedder not reachable: %w", err)
	}
	defer resp.Body.Close()
	err = json.NewDecoder(resp.Body).Decode(&h)
	if err == nil && h.Dim != Dim {
		err = fmt.Errorf("embedder returns %d values, plain.audio.fs expects %d (other model?)", h.Dim, Dim)
	}
	return h, err
}

type AudioResult struct {
	Embedding []float32 `json:"embedding"`
	Windows   int       `json:"windows"`
	Seconds   float64   `json:"seconds"`
	DecodeMs  int       `json:"decodeMs"`
	InferMs   int       `json:"inferMs"`
}

func (c *Client) Audio(ctx context.Context, data []byte) (AudioResult, error) {
	var r AudioResult
	err := c.do(ctx, "/embed/audio", "application/octet-stream", data, &r)
	var bad *json.SyntaxError
	if errors.As(err, &bad) { // an answer that is no JSON, e.g. NaN values: the audio's fault, not an outage
		err = &Error{Status: http.StatusUnprocessableEntity, Msg: "unusable answer: " + err.Error(), unusable: true}
	}
	if err == nil && len(r.Embedding) != Dim {
		err = fmt.Errorf("embedder returned %d values", len(r.Embedding))
	}
	return r, err
}

// Text embeds a search text. Results are kept in a small LRU cache: the same query (paging,
// a second user, going back) does not need the model again.
func (c *Client) Text(ctx context.Context, q string) ([]float32, error) {
	key := strings.ToLower(strings.Join(strings.Fields(q), " "))
	c.mu.Lock()
	if el, ok := c.cache[key]; ok {
		c.order.MoveToFront(el)
		v := el.Value.(*cached).vec
		c.mu.Unlock()
		return v, nil
	}
	c.mu.Unlock()

	body, _ := json.Marshal(map[string][]string{"texts": {q}})
	var r struct {
		Embeddings [][]float32 `json:"embeddings"`
	}
	if err := c.do(ctx, "/embed/text", "application/json", body, &r); err != nil {
		return nil, err
	}
	if len(r.Embeddings) != 1 || len(r.Embeddings[0]) != Dim {
		return nil, errors.New("embedder returned no text vector")
	}
	v := r.Embeddings[0]

	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.cache[key]; !ok {
		c.cache[key] = c.order.PushFront(&cached{key, v})
		if c.order.Len() > textCacheSize {
			old := c.order.Back()
			c.order.Remove(old)
			delete(c.cache, old.Value.(*cached).key)
		}
	}
	return v, nil
}

// Texts embeds several texts (no cache), at most textBatch per request: the descriptions the ai
// atlas names its sound clusters with.
func (c *Client) Texts(ctx context.Context, qs []string) ([][]float32, error) {
	var out [][]float32
	for i := 0; i < len(qs); i += textBatch {
		part := qs[i:min(i+textBatch, len(qs))]
		body, _ := json.Marshal(map[string][]string{"texts": part})
		var r struct {
			Embeddings [][]float32 `json:"embeddings"`
		}
		if err := c.do(ctx, "/embed/text", "application/json", body, &r); err != nil {
			return nil, err
		}
		if len(r.Embeddings) != len(part) {
			return nil, errors.New("embedder returned the wrong number of text vectors")
		}
		out = append(out, r.Embeddings...)
	}
	return out, nil
}

// textBatch: the embedder takes up to 32 texts per request
const textBatch = 32

// Literal is the pgvector text form "[0.1,0.2,...]" (use as $n::vector).
func Literal(v []float32) string {
	var b strings.Builder
	b.Grow(len(v) * 10)
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(x), 'g', 7, 32))
	}
	b.WriteByte(']')
	return b.String()
}
