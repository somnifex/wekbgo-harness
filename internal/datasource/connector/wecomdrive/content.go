package wecomdrive

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

type download struct {
	Content     string
	FileContent string          `json:"file_content"`
	Path        json.RawMessage `json:"file_path"`
	Encoding    string          `json:"content_encoding"`
	Size        int64
	More        bool `json:"has_more"`
	Truncated   bool
}

func (d download) decode(binary bool, expected, limit int64) ([]byte, error) {
	if d.More || d.Truncated {
		return nil, invalidResponse
	}
	if expected > limit || d.Size > limit {
		return nil, tooLarge
	}
	if d.FileContent != "" {
		d.Content = d.FileContent
	}
	if d.Content == "" && len(d.Path) > 0 {
		if binary && d.Encoding == "" {
			d.Encoding = "base64"
		}
		if d.Path[0] == '"' {
			if json.Unmarshal(d.Path, &d.Content) != nil {
				return nil, invalidResponse
			}
		} else {
			var obj struct {
				Content  string
				Encoding string `json:"content_encoding"`
			}
			if json.Unmarshal(d.Path, &obj) != nil {
				return nil, invalidResponse
			}
			d.Content = obj.Content
			if obj.Encoding != "" {
				d.Encoding = obj.Encoding
			}
		}
	}
	var content []byte
	switch strings.ToLower(d.Encoding) {
	case "base64":
		b, err := base64.StdEncoding.DecodeString(d.Content)
		if err != nil {
			return nil, invalidResponse
		}
		content = b
	case "", "plain", "utf8", "utf-8", "text":
		content = []byte(d.Content)
	default:
		return nil, invalidResponse
	}
	n := int64(len(content))
	if n > limit {
		return nil, tooLarge
	}
	if expected > 0 && expected != n || d.Size > 0 && d.Size != n {
		return nil, errors.New("WeCom file size mismatch")
	}
	return content, nil
}

func (c *client) read(ctx context.Context, f entry) ([]byte, error) {
	var data download
	if f.Type == "file" {
		if f.Size > c.limit {
			return nil, tooLarge
		}
		if err := c.call(ctx, "/disk/files/download", map[string]string{"file_id": f.ID}, &data); err != nil {
			return nil, err
		}
		return data.decode(true, f.Size, c.limit)
	}
	id := f.DocID
	if id == "" {
		id = f.URL
	}
	if id == "" {
		return nil, invalidResponse
	}
	if f.Type == "doc" {
		if err := c.call(ctx, "/doc/contents/get", map[string]string{"docid": id, "content_type": "markdown"}, &data); err != nil {
			return nil, err
		}
		return data.decode(false, 0, c.limit)
	}
	var book struct {
		More   bool `json:"has_more"`
		Sheets []struct {
			ID          string `json:"sheet_id"`
			Title, Type string
			Range       string `json:"data_range"`
			Fields      int    `json:"field_count"`
		}
	}
	if err := c.call(ctx, "/"+f.Type+"/get", map[string]string{"docid": id}, &book); err != nil {
		return nil, err
	}
	if book.More {
		return nil, invalidResponse
	}
	var out bytes.Buffer
	for _, sheet := range book.Sheets {
		if f.Type == "smartsheet" && sheet.Type != "" && sheet.Type != "smartsheet" {
			continue
		}
		if sheet.ID == "" {
			return nil, invalidResponse
		}
		params := map[string]any{"docid": id, "sheet_id": sheet.ID}
		remain := c.limit - int64(out.Len())
		var b []byte
		var err error
		if f.Type == "smartsheet" {
			rows := min(100, 9999/max(1, sheet.Fields))
			if rows == 0 {
				return nil, tooLarge
			}
			params["type"], params["key_type"], params["limit"] = "records", "field_title", rows
			b, err = c.records(ctx, params, remain)
		} else {
			params["mode"] = "csv"
			if sheet.Range != "" {
				params["range"] = sheet.Range
			}
			var csv download
			if err := c.call(ctx, "/sheet/ranges/get", params, &csv); err != nil {
				return nil, err
			}
			b, err = csv.decode(false, 0, remain)
		}
		if err != nil {
			return nil, err
		}
		if len(bytes.TrimSpace(b)) == 0 {
			if sheet.Range != "" {
				return nil, invalidResponse
			}
			continue
		}
		fmt.Fprintf(&out, "## %s\n\n%s\n\n", sheet.Title, b)
		if int64(out.Len()) > c.limit {
			return nil, tooLarge
		}
	}
	return out.Bytes(), nil
}

func (c *client) records(ctx context.Context, params map[string]any, limit int64) ([]byte, error) {
	var out bytes.Buffer
	seen := make(map[string]bool)
	for {
		var page struct {
			pagination
			Records []struct{ Values map[string]any }
		}
		if err := c.call(ctx, "/smartsheet/records/list", params, &page); err != nil {
			return nil, err
		}
		for _, row := range page.Records {
			for _, col := range slices.Sorted(maps.Keys(row.Values)) {
				if text := cell(row.Values[col]); text != "" {
					fmt.Fprintf(&out, "- %s: %s\n", col, text)
				}
			}
			out.WriteByte('\n')
			if int64(out.Len()) > limit {
				return nil, tooLarge
			}
		}
		if !page.More {
			return out.Bytes(), nil
		}
		if err := page.advance(seen); err != nil {
			return nil, err
		}
		params["cursor"] = page.Next
	}
}

func cell(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case []any:
		var values []string
		for _, x := range v {
			if s := cell(x); s != "" {
				values = append(values, s)
			}
		}
		return strings.Join(values, ", ")
	case map[string]any:
		for _, k := range []string{"text", "title", "userName", "address"} {
			if s, ok := v[k].(string); ok && s != "" {
				return s
			}
		}
		raw, _ := json.Marshal(v)
		return string(raw)
	default:
		return fmt.Sprint(v)
	}
}
