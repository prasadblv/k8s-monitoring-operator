// Package yamlutil parses YAML documents into normalised maps for the
// packaging validators.
package yamlutil

import (
	"bytes"
	"fmt"
	"io"
	"os"

	"gopkg.in/yaml.v3"
)

// Normalize converts yaml-decoded values into map[string]interface{} trees.
func Normalize(v interface{}) interface{} {
	switch t := v.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(t))
		for k, val := range t {
			out[k] = Normalize(val)
		}
		return out
	case map[interface{}]interface{}:
		out := make(map[string]interface{}, len(t))
		for k, val := range t {
			out[fmt.Sprint(k)] = Normalize(val)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(t))
		for i, val := range t {
			out[i] = Normalize(val)
		}
		return out
	default:
		return v
	}
}

// ParseDocs parses every YAML document in data into normalised maps.
func ParseDocs(data []byte) ([]map[string]interface{}, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var docs []map[string]interface{}
	for {
		var raw interface{}
		err := dec.Decode(&raw)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("parse yaml: %w", err)
		}
		if raw == nil {
			continue
		}
		norm, ok := Normalize(raw).(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("yaml document is not a mapping")
		}
		docs = append(docs, norm)
	}
	return docs, nil
}

// ParseFile parses a YAML file containing one or more documents.
func ParseFile(path string) ([]map[string]interface{}, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	docs, err := ParseDocs(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return docs, nil
}

// ParseOne parses a YAML file expecting exactly one document.
func ParseOne(path string) (map[string]interface{}, error) {
	docs, err := ParseFile(path)
	if err != nil {
		return nil, err
	}
	if len(docs) != 1 {
		return nil, fmt.Errorf("%s: expected 1 yaml document, got %d", path, len(docs))
	}
	return docs[0], nil
}

// Map returns the nested mapping at key, or nil.
func Map(m map[string]interface{}, key string) map[string]interface{} {
	if m == nil {
		return nil
	}
	out, _ := m[key].(map[string]interface{})
	return out
}

// Slice returns the slice at key, or nil.
func Slice(m map[string]interface{}, key string) []interface{} {
	if m == nil {
		return nil
	}
	out, _ := m[key].([]interface{})
	return out
}

// String returns the string at key, or "".
func String(m map[string]interface{}, key string) string {
	if m == nil {
		return ""
	}
	out, _ := m[key].(string)
	return out
}

// StringSlice returns a string slice at key.
func StringSlice(v interface{}) []string {
	items, ok := v.([]interface{})
	if !ok {
		return nil
	}
	var out []string
	for _, item := range items {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
