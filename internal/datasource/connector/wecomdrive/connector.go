package wecomdrive

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/somnifex/wekbgo/internal/datasource"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/utils"
)

type Connector struct{ newClient func(string, string) *client }

func NewConnector() *Connector                      { return &Connector{newClient: open} }
func (*Connector) Type() string                     { return types.ConnectorTypeWeComDrive }
func (*Connector) IsolatesItemIngestFailures() bool { return true }
func (*Connector) ResolveResourceAncestors(context.Context, *types.DataSourceConfig, []string) ([]string, error) {
	return nil, nil
}

func (c *Connector) connect(cfg *types.DataSourceConfig) (*client, error) {
	if cfg == nil {
		return nil, datasource.ErrInvalidConfig
	}
	id, _ := cfg.Credentials["bot_id"].(string)
	secret, _ := cfg.Credentials["bot_secret"].(string)
	id, secret = strings.TrimSpace(id), strings.TrimSpace(secret)
	if id == "" || secret == "" {
		return nil, datasource.ErrInvalidCredentials
	}
	return c.newClient(id, secret), nil
}
func (c *Connector) ValidateCredentials(ctx context.Context, cfg *types.DataSourceConfig) error {
	api, err := c.connect(cfg)
	if err != nil {
		return err
	}
	defer api.http.CloseIdleConnections()
	_, _, err = api.list(ctx, "", "", "", 1)
	return err
}
func (c *Connector) Validate(ctx context.Context, cfg *types.DataSourceConfig) error {
	if err := checkScope(cfg); err != nil {
		return err
	}
	return c.ValidateCredentials(ctx, cfg)
}
func checkScope(cfg *types.DataSourceConfig) error {
	if cfg == nil || len(cfg.ResourceIDs) == 0 {
		return datasource.ErrInvalidConfig
	}
	for _, key := range cfg.ResourceIDs {
		if _, ok := parseKey(key); !ok {
			return datasource.ErrInvalidConfig
		}
	}
	return nil
}

type entry struct {
	ID, Type, Path, DocID string
	Name                  string `json:"file_name"`
	Parent                string `json:"folder_id"`
	Space                 string `json:"space_name"`
	Folder                string `json:"folder_name"`
	Size                  int64  `json:"file_size"`
	URL                   string `json:"doc_url"`
	Updated               string `json:"update_time"`
	Created               string `json:"create_time"`
}

func parseKey(key string) (entry, bool) {
	kind, id, _ := strings.Cut(key, ":")
	if id == "" || len(id) > 512 || strings.ContainsAny(id, ":?#/\\") || strings.IndexFunc(id, unicode.IsSpace) >= 0 || strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return entry{}, false
	}
	switch kind {
	case "folder", "space", "doc", "file", "sheet", "smartsheet":
		return entry{Type: kind, ID: id}, true
	}
	return entry{}, false
}
func (f entry) key() string { return f.Type + ":" + f.ID }
func (f entry) dir() bool   { return f.Type == "folder" || f.Type == "space" }
func (f entry) folder() string {
	p := strings.TrimRight(strings.ReplaceAll(f.Path, "\\", "/"), "/")
	if p == "" {
		p = f.Space
		if f.Folder != "" && f.Folder != p {
			p = path.Join(p, f.Folder)
		}
	} else if path.Base(p) == f.Name {
		p = path.Dir(p)
	}
	return types.NormalizeKnowledgeFolderPath(p)
}
func (f *entry) accepted() bool {
	if f.Type == "word" {
		f.Type = "doc"
	}
	if _, ok := parseKey(f.key()); !ok || f.Name == "" {
		return false
	}
	switch f.Type {
	case "doc":
		return !strings.HasPrefix(f.DocID, "a1_") && !strings.HasPrefix(f.DocID, "b1_")
	case "file":
		return utils.IsSupportedImportExtension(path.Ext(f.Name))
	}
	return true
}
func driveTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t, _ = time.ParseInLocation(time.DateTime, s, time.FixedZone("CST", 8*3600))
	}
	return t
}

type pagination struct {
	More bool   `json:"has_more"`
	Next string `json:"next_cursor"`
}

func (p pagination) advance(seen map[string]bool) error {
	if strings.TrimSpace(p.Next) == "" || len(p.Next) > 4096 || seen[p.Next] {
		return errors.New("invalid WeCom pagination cursor")
	}
	seen[p.Next] = true
	return nil
}
func (c *client) list(ctx context.Context, parent, cursor, query string, n int) ([]entry, string, error) {
	if n < 1 || n > 100 || len(cursor) > 4096 || strings.TrimSpace(cursor) != cursor || len(query) > 512 {
		return nil, "", datasource.ErrInvalidConfig
	}
	params := map[string]any{"limit": n}
	if cursor != "" {
		params["cursor"] = cursor
	}
	endpoint := "/disk/files/list"
	switch {
	case query != "":
		if parent != "" || strings.TrimSpace(query) == "" {
			return nil, "", datasource.ErrInvalidConfig
		}
		endpoint = "/disk/files/search"
		params["keywords"] = []string{query}
	case parent == "":
		params["scope"] = "visible_spaces"
	default:
		dir, ok := parseKey(parent)
		if !ok || !dir.dir() {
			return nil, "", datasource.ErrInvalidConfig
		}
		params["scope"], params["folder_id"] = "folder_children", dir.ID
	}
	var page struct {
		pagination
		Files []entry
	}
	if err := c.call(ctx, endpoint, params, &page); err != nil {
		return nil, "", err
	}
	if page.More {
		if err := page.advance(map[string]bool{cursor: true}); err != nil {
			return nil, "", err
		}
	} else {
		page.Next = ""
	}
	valid := page.Files[:0]
	for _, f := range page.Files {
		if parent != "" && f.Parent != params["folder_id"] || params["scope"] == "visible_spaces" && f.Type != "space" {
			return nil, "", invalidResponse
		}
		if f.accepted() {
			valid = append(valid, f)
		}
	}
	return valid, page.Next, nil
}
func (c *Connector) ListResourcesPage(ctx context.Context, cfg *types.DataSourceConfig, parent, cursor, query string, n int) (*types.ResourcePage, error) {
	api, err := c.connect(cfg)
	if err != nil {
		return nil, err
	}
	defer api.http.CloseIdleConnections()
	rows, next, err := api.list(ctx, parent, cursor, query, n)
	if err != nil {
		return nil, err
	}
	page := &types.ResourcePage{Resources: make([]types.Resource, 0, len(rows)), NextCursor: next}
	for _, f := range rows {
		page.Resources = append(page.Resources, types.Resource{ExternalID: f.key(), Name: f.Name, Type: f.Type, HasChildren: f.dir(), ModifiedAt: driveTime(f.Updated), Metadata: map[string]any{"path": f.folder()}})
	}
	return page, nil
}
func (c *Connector) ListResources(ctx context.Context, cfg *types.DataSourceConfig, parent string) ([]types.Resource, error) {
	var rows []types.Resource
	seen := make(map[string]bool)
	for cursor := ""; !seen[cursor]; {
		seen[cursor] = true
		page, err := c.ListResourcesPage(ctx, cfg, parent, cursor, "", 100)
		if err != nil {
			return nil, err
		}
		rows = append(rows, page.Resources...)
		if page.NextCursor == "" {
			return rows, nil
		}
		cursor = page.NextCursor
	}
	return nil, invalidResponse
}
