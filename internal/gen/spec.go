// Package gen writes the SDK's generated files (*_gen.go) from the API's OpenAPI document:
// one Go type per component schema, one service per tag with a method per operation, the
// Operations table and the stream frame decoder. Run through `go generate` (doc.go).
package gen

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Schema is the part of JSON Schema the API's document uses (zod's draft-2020-12 output).
type Schema struct {
	Ref                  string             `json:"$ref"`
	Type                 string             `json:"type"`
	Description          string             `json:"description"`
	Enum                 []any              `json:"enum"`
	Const                any                `json:"const"`
	Default              any                `json:"default"`
	Items                *Schema            `json:"items"`
	AnyOf                []*Schema          `json:"anyOf"`
	OneOf                []*Schema          `json:"oneOf"`
	Required             []string           `json:"required"`
	Properties           map[string]*Schema `json:"properties"`
	PropertyNames        *Schema            `json:"propertyNames"`
	AdditionalProperties json.RawMessage    `json:"additionalProperties"`

	// propOrder is the order of Properties in the document.
	propOrder []string
}

// UnmarshalJSON keeps the order of "properties".
func (s *Schema) UnmarshalJSON(b []byte) error {
	type plain Schema
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*s = Schema(p)
	var raw struct {
		Properties json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if len(raw.Properties) > 0 {
		keys, err := orderedKeys(raw.Properties)
		if err != nil {
			return err
		}
		s.propOrder = keys
	}
	return nil
}

// additional returns the additionalProperties schema, or nil when it is absent or a boolean.
func (s *Schema) additional() *Schema {
	if len(s.AdditionalProperties) == 0 || s.AdditionalProperties[0] != '{' {
		return nil
	}
	var a Schema
	if json.Unmarshal(s.AdditionalProperties, &a) != nil {
		return nil
	}
	return &a
}

func (s *Schema) isRequired(name string) bool {
	for _, r := range s.Required {
		if r == name {
			return true
		}
	}
	return false
}

// orderedKeys returns the keys of a JSON object in document order.
func orderedKeys(raw []byte) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	var keys []string
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		k, ok := t.(string)
		if !ok {
			return nil, fmt.Errorf("object key %v", t)
		}
		keys = append(keys, k)
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return nil, err
		}
	}
	return keys, nil
}

// Parameter is an operation parameter.
type Parameter struct {
	Name        string  `json:"name"`
	In          string  `json:"in"`
	Required    bool    `json:"required"`
	WasRequired bool    `json:"x-was-required"` // published as required: keeps its plain field
	Description string  `json:"description"`
	Schema      *Schema `json:"schema"`
}

// Op is one operation of the document.
type Op struct {
	OperationID string      `json:"operationId"`
	Summary     string      `json:"summary"`
	Plans       []string    `json:"x-plans"`
	Parameters  []Parameter `json:"parameters"`
	RequestBody *struct {
		Content map[string]struct {
			Schema *Schema `json:"schema"`
		} `json:"content"`
	} `json:"requestBody"`
	Responses map[string]struct {
		Content map[string]struct {
			Schema *Schema `json:"schema"`
		} `json:"content"`
	} `json:"responses"`

	method, path string
}

// Spec is the parsed document, in document order.
type Spec struct {
	Schemas     map[string]*Schema
	SchemaOrder []string
	Ops         []*Op
}

// Parse reads an OpenAPI document.
func Parse(b []byte) (*Spec, error) {
	var doc struct {
		Paths      json.RawMessage `json:"paths"`
		Components struct {
			Schemas json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	s := &Spec{}
	if err := json.Unmarshal(doc.Components.Schemas, &s.Schemas); err != nil {
		return nil, err
	}
	order, err := orderedKeys(doc.Components.Schemas)
	if err != nil {
		return nil, err
	}
	s.SchemaOrder = order
	var paths map[string]map[string]*Op
	if err := json.Unmarshal(doc.Paths, &paths); err != nil {
		return nil, err
	}
	pathOrder, err := orderedKeys(doc.Paths)
	if err != nil {
		return nil, err
	}
	for _, p := range pathOrder {
		for _, m := range []string{"get", "post"} {
			if op := paths[p][m]; op != nil {
				op.method, op.path = m, p
				s.Ops = append(s.Ops, op)
			}
		}
	}
	return s, nil
}

// success returns the 2xx response schema.
func (o *Op) success() (*Schema, error) {
	for _, code := range []string{"200", "201", "202"} {
		if r, ok := o.Responses[code]; ok {
			if c, ok := r.Content["application/json"]; ok && c.Schema != nil {
				return c.Schema, nil
			}
		}
	}
	return nil, fmt.Errorf("%s: no 2xx JSON answer", o.OperationID)
}

// body returns the JSON request body schema, or nil.
func (o *Op) body() *Schema {
	if o.RequestBody == nil {
		return nil
	}
	if c, ok := o.RequestBody.Content["application/json"]; ok {
		return c.Schema
	}
	return nil
}
