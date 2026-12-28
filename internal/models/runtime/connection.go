package runtime

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/somnifex/wekbgo/internal/models/api"
	"github.com/somnifex/wekbgo/internal/models/providers"
	"github.com/somnifex/wekbgo/internal/types"
)

// Connection contains only one configured model's credentials and transport
// settings. It is never cached in the provider registry or model catalog.
type Connection struct {
	Billing     api.Billing
	ModelID     string
	Credentials api.Credentials
	Headers     map[string]string
	Extra       map[string]string
	Client      *http.Client
}

// Endpoint assembles authentication, headers and vendor endpoint routing for
// every capability. Protocol clients receive the result without knowing vendors.
func (r *Resolved) Endpoint(kind types.ModelType, c Connection) (api.Endpoint, error) {
	v := r.Vendor
	creds := c.Credentials
	protocol := v.API
	if kind == types.ModelTypeKnowledgeQA || kind == types.ModelTypeVLLM {
		protocol = r.API
	}
	c.Billing.Kind = kind
	c.Billing.MaxOutputTokens = r.Spec.MaxOutputTokens
	if r.Spec.Cost != nil {
		p := api.Price(*r.Spec.Cost)
		c.Billing.Price = &p
	}
	ep := api.Endpoint{Billing: c.Billing,
		BaseURL: r.BaseURL, Model: r.RemoteModel, ModelID: c.ModelID,
		Client: c.Client,
	}
	if v.Endpoint != nil {
		req := providers.EndpointRequest{
			BaseURL:   r.BaseURL,
			Model:     r.RemoteModel,
			ModelType: kind,
			API:       protocol,
			Extra:     c.Extra,
		}
		if kind == types.ModelTypeEmbedding {
			req.EmbeddingAPI = r.EmbeddingAPI
		}
		// Preserve historical rerank hook input; its routing uses ModelType.
		if kind == types.ModelTypeRerank {
			req.API = ""
		}
		if url, query := v.Endpoint(req); url != "" {
			ep.URL, ep.Query = url, query
		}
	}

	inherit := sameProviderOrigin(v.GetDefaultURL(kind), ep.Resolve(""))
	if inherit && creds.APIKey == "" {
		creds.APIKey = v.DefaultAPIKey
	}
	if v.RequiresAuth && protocol == api.APIAnthropicMessages &&
		(kind == types.ModelTypeKnowledgeQA || kind == types.ModelTypeVLLM) && strings.TrimSpace(creds.APIKey) == "" {
		return api.Endpoint{}, fmt.Errorf("%s provider: API key is required", v.Name)
	}
	headers := make(map[string]string, len(v.Headers)+len(c.Headers))
	for k, val := range v.Headers {
		headers[http.CanonicalHeaderKey(k)] = val
	}
	if inherit {
		for k, val := range v.DeploymentHeaders {
			headers[http.CanonicalHeaderKey(k)] = val
		}
	}
	for k, val := range c.Headers {
		headers[http.CanonicalHeaderKey(k)] = val
	}

	ep.Auth = v.AuthFunc(protocol, creds)
	ep.Headers = headers
	return ep, nil
}

func sameProviderOrigin(a, b string) bool {
	normalize := func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
			return ""
		}
		port := u.Port()
		if port == "" {
			port = "443"
			if u.Scheme == "http" {
				port = "80"
			}
		}
		p, err := strconv.ParseUint(port, 10, 16)
		if err != nil || p == 0 {
			return ""
		}
		return u.Scheme + "://" + strings.TrimSuffix(strings.ToLower(u.Hostname()), ".") + ":" + strconv.FormatUint(p, 10)
	}
	origin := normalize(a)
	return origin != "" && origin == normalize(b)
}
