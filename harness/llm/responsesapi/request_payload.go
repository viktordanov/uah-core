package responsesapi

import (
	"errors"
	"io"
	"net/http"
)

// requestPayload owns an immutable envelope and input. A verified prefix
// can have empty slots backed by pending. HTTP and traces reconstruct the
// complete body. A continuing WebSocket can use just the encoded suffix.
type requestPayload struct {
	envelope []byte
	input    requestInputItems
	offset   int // position of the 0 in "input":[0], or len(envelope) without input
	size     int64
	keys     requestKeys
	pending  *pendingInput
}

func newRequestPayload(envelope []byte, pos inputPosition, input requestInputItems) (*requestPayload, error) {
	p := &requestPayload{envelope: envelope, input: input, offset: len(envelope), size: int64(len(envelope))}
	if len(input) == 0 {
		return p, nil
	}
	if pos <= 0 || int(pos)+1 >= len(envelope) || envelope[pos-1] != '[' || envelope[pos] != '0' || envelope[pos+1] != ']' {
		return nil, errors.New("missing request input array")
	}
	p.offset = int(pos)
	p.size += int64(len(input) - 2) // commas, less the sentinel
	for _, item := range input {
		p.size += int64(len(item))
	}
	return p, nil
}

func (p *requestPayload) open() (io.ReadCloser, error) {
	return p.reader(), nil
}

func (p *requestPayload) reader() *payloadReader {
	return &payloadReader{body: p, remaining: p.envelope[:p.offset]}
}

// bytes materializes a contiguous copy only for a caller that requested a trace.
func (p *requestPayload) bytes() []byte {
	buf := make([]byte, p.size)
	n, _ := p.reader().Read(buf)
	return buf[:n]
}

// webSocketPayload only takes the fast path for our own untouched reader.
// Any middleware that wraps or consumes the body gets the regular JSON path.
func webSocketPayload(body io.ReadCloser) (*requestPayload, error) {
	defer body.Close()
	if r, ok := body.(*payloadReader); ok && r.next == 0 && len(r.remaining) == r.body.offset {
		return r.body, nil
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}
	return newRequestPayload(data, 0, nil)
}

func (p *requestPayload) webSocketRequest() (wsRequest, error) {
	r, err := parseWSRequest(p.envelope)
	r.size = p.size
	if len(p.input) != 0 {
		r.input = p.input
		r.keys, r.pending = p.keys, p.pending
	}
	return r, err
}

func (p *requestPayload) replay(req *http.Request) *http.Request {
	clone := req.Clone(req.Context())
	clone.Body, clone.ContentLength, clone.GetBody = p.reader(), p.size, p.open
	return clone
}

// payloadReader owns only its position. Retries and redirects can read
// independently, even while the transport finishes closing another attempt.
type payloadReader struct {
	body      *requestPayload
	remaining []byte
	next      int
}

func (r *payloadReader) Close() error { return nil }

func (r *payloadReader) Read(dst []byte) (int, error) {
	if r.body.pending != nil {
		full, err := r.body.pending.full(r.body.input)
		if err != nil {
			return 0, err
		}
		copyBody := *r.body
		copyBody.input, copyBody.pending = full, nil
		r.body = &copyBody
	}
	n := 0
	for n < len(dst) {
		if len(r.remaining) != 0 {
			m := copy(dst[n:], r.remaining)
			r.remaining = r.remaining[m:]
			n += m
			continue
		}
		switch {
		case r.next < len(r.body.input):
			if r.next > 0 {
				dst[n] = ','
				n++
			}
			r.remaining = r.body.input[r.next]
		case r.next == len(r.body.input) && r.next != 0:
			r.remaining = r.body.envelope[r.body.offset+1:]
		default:
			if n == 0 {
				return 0, io.EOF
			}
			return n, nil
		}
		r.next++
	}
	return n, nil
}
