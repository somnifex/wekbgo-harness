package wecomdrive

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/somnifex/wekbgo/internal/datasource"
	"github.com/somnifex/wekbgo/internal/types"
)

// A retry resumes the last uncompleted page in each directory. Completed
// children are skipped without counting them again, even for overlapping roots.
type progress struct {
	Fingerprints map[string]string
	Completed    map[string]bool
	Pages        map[string]string
	History      map[string]map[string]bool
}

type run struct {
	api     *client
	h       datasource.StreamHandler
	state   progress
	cursor  *types.SyncCursor
	active  map[string]bool
	pending int
	saved   time.Time
}

func (c *Connector) FetchStream(ctx context.Context, cfg *types.DataSourceConfig, old *types.SyncCursor, h datasource.StreamHandler) (*types.SyncCursor, error) {
	if err := checkScope(cfg); err != nil {
		return nil, err
	}
	api, err := c.connect(cfg)
	if err != nil {
		return nil, err
	}
	defer api.http.CloseIdleConnections()
	keys, _ := json.Marshal(cfg.ResourceIDs)
	scope := fmt.Sprintf("%x", sha256.Sum256([]byte(api.bot+"\x00"+string(keys))))
	r := run{api: api, h: h, active: map[string]bool{}, saved: time.Now(), cursor: &types.SyncCursor{LastSchemaHash: scope, ConnectorCursor: map[string]any{}}}
	if old != nil && old.LastSchemaHash == scope {
		raw, _ := json.Marshal(old.ConnectorCursor["drive"])
		if err := json.Unmarshal(raw, &r.state); err != nil {
			return nil, err
		}
	}
	if r.state.Fingerprints == nil {
		r.state.Fingerprints = map[string]string{}
	}
	if r.state.Completed == nil || r.state.Pages == nil || r.state.History == nil {
		r.state.Completed = map[string]bool{}
		r.state.Pages = map[string]string{}
		r.state.History = map[string]map[string]bool{}
	}
	labels, _ := cfg.Settings["wecom_names"].(map[string]any)
	for _, key := range cfg.ResourceIDs {
		f, _ := parseKey(key)
		attrs, _ := labels[key].(map[string]any)
		f.Name, _ = attrs["name"].(string)
		f.Path, _ = attrs["path"].(string)
		if err := r.visit(ctx, f, key); err != nil {
			if errors.Is(err, datasource.ErrRateLimited) {
				if e := r.save(ctx); e != nil {
					return nil, e
				}
			}
			return nil, err
		}
	}
	for id := range r.state.Fingerprints {
		if !r.state.Completed[id] {
			delete(r.state.Fingerprints, id)
		}
	}
	r.cursor.LastSyncTime = time.Now().UTC()
	r.cursor.ConnectorCursor["drive"] = progress{Fingerprints: r.state.Fingerprints}
	return r.cursor, ctx.Err()
}
func (r *run) save(ctx context.Context) error {
	r.cursor.ConnectorCursor["drive"] = r.state
	r.pending = 0
	r.saved = time.Now()
	return r.h.Checkpoint(ctx, r.cursor)
}
func (r *run) visit(ctx context.Context, f entry, root string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.state.Completed[f.ID] || r.active[f.ID] {
		return nil
	}
	r.active[f.ID] = true
	defer delete(r.active, f.ID)
	if f.dir() {
		if r.state.History[f.ID] == nil {
			r.state.History[f.ID] = map[string]bool{}
		}
		for {
			children, next, err := r.api.list(ctx, f.key(), r.state.Pages[f.ID], "", 100)
			if err != nil {
				return err
			}
			if next != "" && r.state.History[f.ID][next] {
				return invalidResponse
			}
			for _, child := range children {
				if child.Path == "" && f.Name != "" {
					child.Path = path.Join(f.folder(), datasource.SanitizeFileName(f.Name), child.Name)
				}
				if err := r.visit(ctx, child, root); err != nil {
					return err
				}
			}
			if next == "" {
				break
			}
			r.state.History[f.ID][next] = true
			r.state.Pages[f.ID] = next
			if err := r.save(ctx); err != nil {
				return err
			}
		}
		delete(r.state.History, f.ID)
		delete(r.state.Pages, f.ID)
	} else {
		if err := r.leaf(ctx, f, root); err != nil {
			return err
		}
	}
	r.state.Completed[f.ID] = true
	r.pending++
	if r.pending >= 25 || time.Since(r.saved) >= 30*time.Second {
		return r.save(ctx)
	}
	return nil
}
func (r *run) leaf(ctx context.Context, f entry, root string) error {
	var err error
	if root == f.key() {
		var meta struct{ File entry }
		err = r.api.call(ctx, "/disk/files/get", map[string]string{"file_id": f.ID}, &meta)
		if err == nil {
			if !meta.File.accepted() || meta.File.key() != root {
				err = invalidResponse
			} else {
				f = meta.File
			}
		}
	}
	item := f.item(root)
	if err == nil {
		item.Content, err = r.api.read(ctx, f)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil && len(item.Content) == 0 {
		err = errors.New("empty WeCom document")
	}
	if err != nil {
		if errors.Is(err, datasource.ErrRateLimited) || errors.Is(err, datasource.ErrInvalidCredentials) || errors.Is(err, expired) {
			return err
		}
		item.Metadata["error"] = err.Error()
		if errors.Is(err, tooLarge) {
			item.Metadata["error_reason_code"] = "wecom_drive_file_too_large"
		}
		err = r.h.Emit(ctx, item)
		if errors.Is(err, datasource.ErrItemIngestFailed) {
			return nil
		}
		return err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(item.Content))
	fingerprint := fmt.Sprintf("%x", sha256.Sum256([]byte(item.FileName+"\x00"+digest)))
	if r.state.Fingerprints[f.ID] == fingerprint {
		datasource.RecordUnchangedItem(r.h)
		return nil
	}
	item.Metadata["content_sha256"] = digest
	if err := r.h.Emit(ctx, item); err != nil {
		if errors.Is(err, datasource.ErrItemIngestFailed) {
			return nil
		}
		return err
	}
	r.state.Fingerprints[f.ID] = fingerprint
	return nil
}
func (f entry) item(root string) types.FetchedItem {
	ext := ".md"
	if f.Type == "file" {
		ext = path.Ext(f.Name)
	}
	name := path.Join(f.folder(), datasource.SanitizeFileName(strings.TrimSuffix(f.Name, ext))+ext)
	meta := map[string]string{"channel": types.ChannelWeComDrive}
	if u, err := url.Parse(f.URL); err == nil && u.Scheme == "https" && u.Host == "doc.weixin.qq.com" && u.User == nil && u.Path != "" {
		u.RawQuery, u.Fragment, u.ForceQuery = "", "", false
		meta["source_url"] = types.ValidSourceURL(u.String())
	}
	return types.FetchedItem{Title: f.Name, FileName: name, ContentType: mime.TypeByExtension(ext), ExternalID: types.ChannelWeComDrive + ":" + f.ID, SourceResourceID: root, Metadata: meta, UpdatedAt: driveTime(f.Updated), CreatedAt: driveTime(f.Created)}
}

type buffer struct{ items []types.FetchedItem }

func (b *buffer) Emit(_ context.Context, item types.FetchedItem) error {
	b.items = append(b.items, item)
	return nil
}
func (*buffer) Checkpoint(context.Context, *types.SyncCursor) error { return nil }
func (c *Connector) FetchIncremental(ctx context.Context, cfg *types.DataSourceConfig, old *types.SyncCursor) ([]types.FetchedItem, *types.SyncCursor, error) {
	var b buffer
	next, err := c.FetchStream(ctx, cfg, old, &b)
	return b.items, next, err
}
func (c *Connector) FetchAll(ctx context.Context, cfg *types.DataSourceConfig, ids []string) ([]types.FetchedItem, error) {
	if cfg == nil {
		return nil, datasource.ErrInvalidConfig
	}
	copyConfig := *cfg
	copyConfig.ResourceIDs = ids
	items, _, err := c.FetchIncremental(ctx, &copyConfig, nil)
	return items, err
}
