package wecomdrive

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/somnifex/wekbgo/internal/datasource"
	"github.com/somnifex/wekbgo/internal/utils"
)

var (
	expired         = errors.New("WeCom token expired")
	invalidResponse = errors.New("invalid WeCom response")
	tooLarge        = errors.New("WeCom file exceeds upload limit")
)

// Each serial traversal or picker request owns its token.
type client struct {
	bot, secret, token string
	http               *http.Client
	limit              int64
	window             *requestWindow
}

func open(bot, secret string) *client {
	h := datasource.NewConnectorHTTPClient(120 * time.Second)
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client{bot: bot, secret: secret, http: h, limit: utils.GetMaxFileSize(), window: &driveWindow}
}

type status struct {
	ErrCode int
	Error   struct{ Code int }
}

func (s status) check() error {
	for _, code := range []int{s.ErrCode, s.Error.Code} {
		switch code {
		case 0:
			continue
		case 850005:
			return datasource.ErrRateLimited
		case 853004:
			return expired
		default:
			return fmt.Errorf("WeCom API error %d", code)
		}
	}
	return nil
}

type response struct {
	status
	Token   string
	Results string `json:"results_json"`
}

type gateway struct {
	status
	Result, TaskID string
	Mode           int `json:"poll_mode"`
	Poll           *struct {
		Done     bool
		Interval uint32  `json:"polling_interval_ms"`
		Timeout  *uint32 `json:"task_timeout"`
	} `json:"long_task_poll"`
}

func (c *client) post(ctx context.Context, path, task string, params any) (response, error) {
	var out response
	raw, err := json.Marshal(params)
	if err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://qyapi.weixin.qq.com"+path, bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if task != "" {
		req.Header.Set("X-Long-Poll-TaskId", task)
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, errors.New("WeCom request failed")
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 429:
		return out, datasource.ErrRateLimited
	case 401, 403:
		return out, datasource.ErrInvalidCredentials
	}
	if res.StatusCode/100 != 2 {
		return out, fmt.Errorf("WeCom HTTP %d", res.StatusCode)
	}
	maxBytes := (c.limit+2)/3*4 + (1 << 20)
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil {
		return out, err
	}
	if int64(len(body)) > maxBytes {
		return out, tooLarge
	}
	if json.Unmarshal(body, &out) != nil {
		return out, invalidResponse
	}
	return out, out.check()
}

func (c *client) authenticate(ctx context.Context) error {
	return c.window.do(ctx, c.bot, func() error {
		var random [4]byte
		if _, err := rand.Read(random[:]); err != nil {
			return err
		}
		now := time.Now()
		nonce := fmt.Sprintf("cli_%d_%x", now.UnixMilli(), random)
		signature := sha256.Sum256([]byte(fmt.Sprintf("%s%s%d%s", c.secret, c.bot, now.Unix(), nonce)))
		r, err := c.post(ctx, "/cgi-bin/aibot/cli/get_cli_config", "", map[string]any{
			"time": now.Unix(), "bot_id": c.bot, "nonce": nonce, "bind_source": 1, "signature": fmt.Sprintf("%x", signature),
		})
		if err != nil {
			return err
		}
		if r.Token == "" {
			return datasource.ErrInvalidCredentials
		}
		c.token = r.Token
		return nil
	})
}

func (c *client) invoke(ctx context.Context, path, task string, body map[string]string) (*gateway, error) {
	var g *gateway
	err := c.window.do(ctx, c.bot, func() error {
		res, err := c.post(ctx, "/cli"+path, task, body)
		if err != nil {
			return err
		}
		g = nil
		if json.Unmarshal([]byte(res.Results), &g) != nil || g == nil {
			return invalidResponse
		}
		if err := g.check(); err != nil {
			return err
		}
		if (g.Poll != nil && !g.Poll.Done) || (g.Poll == nil && g.TaskID != "") {
			return nil
		}
		var st *status
		if json.Unmarshal([]byte(g.Result), &st) != nil || st == nil {
			return invalidResponse
		}
		return st.check()
	})
	return g, err
}

func (c *client) call(ctx context.Context, path string, params any, dst any) error {
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	body := map[string]string{"payload": string(data)}
	var header string
	var started time.Time
	refreshed, hasDeadline := false, false
	for {
		if c.token == "" {
			if err := c.authenticate(ctx); err != nil {
				return err
			}
		}
		g, err := c.invoke(ctx, path, header, body)
		if errors.Is(err, expired) && !refreshed {
			c.token = ""
			refreshed = true
			continue
		}
		if err != nil {
			return err
		}
		if started.IsZero() && g.TaskID != "" && (g.Poll == nil || !g.Poll.Done) {
			started = time.Now()
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, 120*time.Second)
			defer cancel()
			switch g.Mode {
			case 0:
				id, _ := json.Marshal(map[string]string{"taskid": g.TaskID})
				path = "/task/query"
				body = map[string]string{"method": "PollClawLongTask", "payload": string(id)}
			case 1:
				header = g.TaskID
				body = map[string]string{}
			default:
				return invalidResponse
			}
			if g.Poll == nil {
				continue
			}
		}
		if started.IsZero() && g.Poll == nil || g.Poll != nil && g.Poll.Done {
			if json.Unmarshal([]byte(g.Result), dst) != nil {
				return invalidResponse
			}
			return nil
		}
		if g.Poll == nil || started.IsZero() {
			return invalidResponse
		}
		if !hasDeadline && g.Poll.Timeout != nil {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, started.Add(time.Duration(*g.Poll.Timeout)*time.Second))
			defer cancel()
			hasDeadline = true
		}
		if err := wait(ctx, max(500*time.Millisecond, time.Duration(g.Poll.Interval)*time.Millisecond)); err != nil {
			return err
		}
	}
}
