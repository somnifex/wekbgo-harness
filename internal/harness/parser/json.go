package parser

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Read leaves in source order. JSON Pointers distinguish keys containing slash
// characters and keep array indexes attached to a value in short search hits.
func readJSON(data []byte) (string, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var out strings.Builder
	var visit func(string, int) error
	visit = func(pointer string, depth int) error {
		if depth > 64 || len(pointer) > 8192 {
			return fmt.Errorf("JSON 层级过深，字节位置 %d", d.InputOffset())
		}
		tok, err := d.Token()
		if err != nil {
			return ErrFormat
		}
		delim, container := tok.(json.Delim)
		if !container || !d.More() {
			value, err := json.Marshal(tok)
			if err != nil {
				return ErrFormat
			}
			if container {
				if _, err = d.Token(); err != nil {
					return ErrFormat
				}
				if delim == '[' {
					value = []byte("[]")
				} else {
					value = []byte("{}")
				}
			}
			key, _ := json.Marshal(pointer)
			if out.Len()+len(key)+len(value)+3 > maxResult {
				return ErrLimit
			}
			out.Write(key)
			out.WriteString(": ")
			out.Write(value)
			out.WriteByte('\n')
			return nil
		}
		for i := 0; d.More(); i++ {
			part := strconv.Itoa(i)
			if delim == '{' {
				k, e := d.Token()
				if e != nil {
					return ErrFormat
				}
				name, ok := k.(string)
				if !ok {
					return ErrFormat
				}
				part = strings.ReplaceAll(strings.ReplaceAll(name, "~", "~0"), "/", "~1")
			}
			if e := visit(pointer+"/"+part, depth+1); e != nil {
				return e
			}
		}
		if _, err = d.Token(); err != nil {
			return ErrFormat
		}
		return nil
	}
	if e := visit("", 0); e != nil {
		return "", e
	}
	if _, e := d.Token(); e != io.EOF {
		return "", fmt.Errorf("JSON 根对象后有多余内容，字节位置 %d", d.InputOffset())
	}
	return out.String(), nil
}
