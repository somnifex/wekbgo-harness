package opensearch

import (
	"encoding/json"
	osapi "github.com/opensearch-project/opensearch-go/v4/opensearchapi"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestAliasMappingRequiresFilterFields(t *testing.T) {
	cfg, err := buildInternalCfg(nil)
	require.NoError(t, err)
	body, err := buildIndexMapping(cfg, 512)
	require.NoError(t, err)
	var mapping map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body, &mapping))
	resp := &osapi.MappingGetResp{Indices: map[string]struct {
		Mappings json.RawMessage `json:"mappings"`
	}{"custom_v1": {Mappings: mapping["mappings"]}}}
	fp, err := extractMappingFingerprintFromResp(resp, "custom")
	require.NoError(t, err)
	require.Equal(t, 512, fp.Dimension)
	require.NoError(t, json.Unmarshal([]byte(`{"custom_v1":{"mappings":{"properties":{}}}}`), &resp.Indices))
	_, err = extractMappingFingerprintFromResp(resp, "custom")
	require.ErrorIs(t, err, ErrConfigInvalid)
}
