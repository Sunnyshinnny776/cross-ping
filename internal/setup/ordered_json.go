package setup

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"slices"
)

type jsonMember struct {
	name  string
	value jsontext.Value
}

// orderedObject keeps nested values in wire form so that editing a sibling
// cannot round a number or reorder another provider's configuration.
type orderedObject []jsonMember

func (o orderedObject) get(name string) jsontext.Value {
	for _, m := range o {
		if m.name == name {
			return m.value.Clone()
		}
	}
	return nil
}

// set replaces a value in place, appends a new key, or removes it for nil.
func (o *orderedObject) set(name string, value jsontext.Value) {
	for i, m := range *o {
		if m.name != name {
			continue
		}
		if value == nil {
			*o = slices.Delete(*o, i, i+1)
		} else {
			(*o)[i].value = value.Clone()
		}
		return
	}
	if value != nil {
		*o = append(*o, jsonMember{name, value.Clone()})
	}
}

func readJSONObject(input []byte) (orderedObject, error) {
	d := jsontext.NewDecoder(bytes.NewReader(input), jsontext.AllowDuplicateNames(true))
	start, err := d.ReadToken()
	if err != nil {
		return nil, err
	}
	if start.Kind() != '{' {
		return nil, errors.New("expected a JSON object")
	}
	var members orderedObject
	positions := make(map[string]int)
	for d.PeekKind() != '}' {
		key, err := d.ReadToken()
		if err != nil {
			return nil, err
		}
		name := key.String()
		value, err := d.ReadValue()
		if err != nil {
			return nil, err
		}
		value, err = collapseDuplicateNames(value)
		if err != nil {
			return nil, err
		}
		if i, exists := positions[name]; exists {
			members[i].value = value
		} else {
			positions[name] = len(members)
			members = append(members, jsonMember{name, value})
		}
	}
	if _, err := d.ReadToken(); err != nil {
		return nil, err
	}
	if _, err := d.ReadToken(); err != io.EOF {
		return nil, errors.New("unexpected data after JSON object")
	}
	return members, nil
}

// The decoder has already validated this value with duplicate names allowed.
// Most values can be kept verbatim; descend only when an object has duplicates.
func collapseDuplicateNames(value jsontext.Value) (jsontext.Value, error) {
	if value.IsValid() {
		return value.Clone(), nil
	}
	if value.Kind() == '{' {
		members, err := readJSONObject(value)
		if err != nil {
			return nil, err
		}
		return members.encode(false)
	}
	d := jsontext.NewDecoder(bytes.NewReader(value), jsontext.AllowDuplicateNames(true))
	var out bytes.Buffer
	e := jsontext.NewEncoder(&out)
	if _, err := d.ReadToken(); err != nil {
		return nil, err
	}
	if err := e.WriteToken(jsontext.BeginArray); err != nil {
		return nil, err
	}
	for d.PeekKind() != ']' {
		element, err := d.ReadValue()
		if err != nil {
			return nil, err
		}
		element, err = collapseDuplicateNames(element)
		if err != nil {
			return nil, err
		}
		if err := e.WriteValue(element); err != nil {
			return nil, err
		}
	}
	if err := e.WriteToken(jsontext.EndArray); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// editJSONObject validates the entire object before invoking edit. The caller
// writes only changed output, and only on success. A failed edit yields no bytes.
func editJSONObject(input []byte, edit func(*orderedObject) error) ([]byte, error) {
	members, err := readJSONObject(input)
	if err != nil {
		return nil, err
	}
	before := slices.Clone(members)
	if err := edit(&members); err != nil {
		return nil, err
	}
	if slices.EqualFunc(before, members, func(a, b jsonMember) bool {
		return a.name == b.name && bytes.Equal(a.value, b.value)
	}) {
		return input, nil
	}
	return members.encode(true)
}

func (members orderedObject) encode(multiline bool) ([]byte, error) {
	var out bytes.Buffer
	e := jsontext.NewEncoder(&out, jsontext.WithIndent("  "), jsontext.Multiline(multiline))
	if err := e.WriteToken(jsontext.BeginObject); err != nil {
		return nil, err
	}
	for _, m := range members {
		if err := e.WriteToken(jsontext.String(m.name)); err != nil {
			return nil, err
		}
		if err := e.WriteValue(m.value); err != nil {
			return nil, fmt.Errorf("JSON member %q: %w", m.name, err)
		}
	}
	if err := e.WriteToken(jsontext.EndObject); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
