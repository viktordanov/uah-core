// Package itemdata decodes the tagged Data field shared by session and model items.
package itemdata

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
)

// Payload reads directly into the concrete value when the tag precedes Data,
// as it does in logs we write. Other JSON writers can put Data first. In
// that case alone, save it until the surrounding object has been decoded.
type Payload[K ~string] struct {
	Tag    *K
	Decode func(K, *jsontext.Decoder) (any, error)

	deferred jsontext.Value
	value    any
}

func (p *Payload[K]) UnmarshalJSONFrom(in *jsontext.Decoder) error {
	if *p.Tag == "" {
		return json.UnmarshalDecode(in, &p.deferred)
	}
	v, err := p.Decode(*p.Tag, in)
	p.value = v
	return err
}

func (p *Payload[K]) Value() (any, error) {
	// A JSON null zeroes the enclosing item, including the tag pointer
	// that the caller set before decoding.
	if p.Tag == nil {
		return nil, fmt.Errorf("item must not be null")
	}
	if p.deferred != nil {
		return p.Decode(*p.Tag, jsontext.NewDecoder(bytes.NewReader(p.deferred)))
	}
	if p.value == nil {
		return nil, fmt.Errorf("%s data missing", *p.Tag)
	}
	return p.value, nil
}
