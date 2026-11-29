package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Entry represents one key/value pair inside an OrderedMap.
type Entry[V any] struct {
	Key   string
	Value V
}

// OrderedMap preserves JSON object key insertion order across unmarshal and marshal.
type OrderedMap[V any] struct {
	Entries []Entry[V]
}

// NewOrderedMap constructs an empty OrderedMap.
func NewOrderedMap[V any]() *OrderedMap[V] {
	return &OrderedMap[V]{}
}

// Len returns the number of entries.
func (m *OrderedMap[V]) Len() int {
	if m == nil {
		return 0
	}
	return len(m.Entries)
}

// Get retrieves the value for key if present.
func (m *OrderedMap[V]) Get(key string) (V, bool) {
	var zero V
	if m == nil {
		return zero, false
	}
	for _, e := range m.Entries {
		if e.Key == key {
			return e.Value, true
		}
	}
	return zero, false
}

// Set inserts or replaces key while keeping existing position on update.
func (m *OrderedMap[V]) Set(key string, val V) {
	for i := range m.Entries {
		if m.Entries[i].Key == key {
			m.Entries[i].Value = val
			return
		}
	}
	m.Entries = append(m.Entries, Entry[V]{Key: key, Value: val})
}

// Keys returns all keys in insertion order.
func (m *OrderedMap[V]) Keys() []string {
	if m == nil {
		return nil
	}
	out := make([]string, len(m.Entries))
	for i, e := range m.Entries {
		out[i] = e.Key
	}
	return out
}

// MarshalJSON writes entries as a JSON object in deterministic insertion order.
func (m *OrderedMap[V]) MarshalJSON() ([]byte, error) {
	if m == nil {
		return []byte("null"), nil
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, e := range m.Entries {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := json.Marshal(e.Key)
		if err != nil {
			return nil, err
		}
		vb, err := json.Marshal(e.Value)
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(vb)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// UnmarshalJSON reads a JSON object while preserving field order.
func (m *OrderedMap[V]) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		m.Entries = nil
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return errors.New("expected JSON object")
	}

	var entries []Entry[V]
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := kt.(string)
		if !ok {
			return fmt.Errorf("expected string key, got %T", kt)
		}
		var val V
		if err := dec.Decode(&val); err != nil {
			return fmt.Errorf("decode key %q: %w", key, err)
		}
		replaced := false
		for i := range entries {
			if entries[i].Key == key {
				entries[i].Value = val
				replaced = true
				break
			}
		}
		if !replaced {
			entries = append(entries, Entry[V]{Key: key, Value: val})
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return err
	}
	if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
		return errors.New("expected closing '}'")
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("unexpected trailing tokens after JSON object")
	}
	m.Entries = entries
	return nil
}
