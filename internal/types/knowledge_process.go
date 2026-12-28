package types

// KnowledgeProcessOverrides stores per-upload parse config overrides in knowledge metadata.
type KnowledgeProcessOverrides struct {
	// SummaryEnabled defaults to true when omitted for backward compatibility.
	SummaryEnabled           *bool                             `json:"summary_enabled,omitempty"`
	ParserEngineRules        []ParserEngineRule                `json:"parser_engine_rules,omitzero"`
	ChunkingConfig           *ChunkingConfigOverride           `json:"chunking_config,omitempty"`
	EnableMultimodel         *bool                             `json:"enable_multimodel,omitempty"`
	VLMConfig                *VLMConfigOverride                `json:"vlm_config,omitempty"`
	ASRConfig                *ASRConfigOverride                `json:"asr_config,omitempty"`
	QuestionGenerationConfig *QuestionGenerationConfigOverride `json:"question_generation_config,omitempty"`
	GraphEnabled             *bool                             `json:"graph_enabled,omitempty"`
	// ImageAttrsEnabled overrides the knowledge base's attribute-observed image
	// pipeline switch for this one document. nil keeps the knowledge base's
	// setting.
	ImageAttrsEnabled *bool `json:"image_attrs_enabled,omitempty"`
	// ImagePipelineID overrides which image pipeline runs for this one
	// document. nil keeps the knowledge base's resolved pipeline. When set,
	// ImagePipelineParams travels with it: the params of one pipeline are
	// meaningless to another, so the pair is replaced as a unit.
	ImagePipelineID *ImagePipelineID `json:"image_pipeline,omitempty"`
	// ImagePipelineParams are the overridden pipeline's private tunables. They
	// are only applied together with ImagePipelineID.
	ImagePipelineParams map[string]any `json:"image_pipeline_params,omitempty"`
	// ImageVectorEnabled overrides image vector indexing for this document.
	// It does not change the KB-wide retrieval setting or embedding model.
	ImageVectorEnabled *bool `json:"image_vector_enabled,omitempty"`
	// ImageActions overrides rows of the attribute->work table for this document
	// (merged per action key on top of the knowledge base's table).
	// nil keeps the knowledge base's setting.
	ImageActions          *ImageActionsConfig    `json:"image_actions,omitempty"`
	ExtractConfig         *ExtractConfigOverride `json:"extract_config,omitempty"`
	ParserEngineOverrides map[string]string      `json:"parser_engine_overrides,omitempty"`
}

// Pointers distinguish inheritance from an explicit zero, false or empty list.
type ChunkingConfigOverride struct {
	ChunkSize                 *int                `json:"chunk_size,omitempty"`
	ChunkOverlap              *int                `json:"chunk_overlap,omitempty"`
	Separators                *[]string           `json:"separators,omitempty"`
	ParserEngineRules         *[]ParserEngineRule `json:"parser_engine_rules,omitempty"`
	EnableParentChild         *bool               `json:"enable_parent_child,omitempty"`
	ParentChunkSize           *int                `json:"parent_chunk_size,omitempty"`
	ChildChunkSize            *int                `json:"child_chunk_size,omitempty"`
	Strategy                  *string             `json:"strategy,omitempty"`
	TokenLimit                *int                `json:"token_limit,omitempty"`
	Languages                 *[]string           `json:"languages,omitempty"`
	TableMetadataInstructions *string             `json:"table_metadata_instructions,omitempty"`
}

type ExtractConfigOverride struct {
	Enabled            *bool             `json:"enabled,omitempty"`
	Text               *string           `json:"text,omitempty"`
	Tags               *[]string         `json:"tags,omitempty"`
	Nodes              *[]*GraphNode     `json:"nodes,omitempty"`
	Relations          *[]*GraphRelation `json:"relations,omitempty"`
	CustomInstructions *string           `json:"custom_instructions,omitempty"`
}

type VLMConfigOverride struct {
	Enabled             *bool   `json:"enabled,omitempty"`
	ModelID             *string `json:"model_id,omitempty"`
	DescriptionLanguage *string `json:"description_language,omitempty"`
	CustomInstructions  *string `json:"custom_instructions,omitempty"`
}

type ASRConfigOverride struct {
	Enabled  *bool   `json:"enabled,omitempty"`
	ModelID  *string `json:"model_id,omitempty"`
	Language *string `json:"language,omitempty"`
}

type QuestionGenerationConfigOverride struct {
	ModelID            *string `json:"model_id,omitempty"`
	Enabled            *bool   `json:"enabled,omitempty"`
	QuestionCount      *int    `json:"question_count,omitempty"`
	CustomInstructions *string `json:"custom_instructions,omitempty"`
}

// EffectiveProcessConfig is the merged view used by the parse pipeline.
type EffectiveProcessConfig struct {
	SummaryEnabled           bool
	ChunkingConfig           ChunkingConfig
	EnableMultimodel         bool
	VLMConfig                VLMConfig
	ASRConfig                ASRConfig
	QuestionGenerationConfig QuestionGenerationConfig
	GraphEnabled             bool
	ImageAttrsEnabled        bool
	ImageVectorEnabled       bool
	ImageActions             ImageActionsConfig
	ImagePipelineID          ImagePipelineID
	// ImagePipelineParams carries every setting that pipeline declares, each
	// under that pipeline's slot — including the ones this layer needs to read
	// (the page-straightening mode, the OCR fallback clause). There is no second
	// copy of them above: a run reads this map for them, and the trace echoes
	// the same map, so what ran and what was recorded cannot disagree.
	ImagePipelineParams map[string]any
	ExtractConfig       ExtractConfig
}

// IsDocumentParserOption excludes connection details and system-only settings.
func IsDocumentParserOption(key string) bool {
	switch key {
	case "pdf_force_scanned", "xlsx_first_row_as_header", "xlsx_percent_as_text",
		"mineru_enable_formula", "mineru_enable_table", "mineru_enable_ocr", "mineru_parse_method", "mineru_language",
		"mineru_cloud_enable_formula", "mineru_cloud_enable_table", "mineru_cloud_enable_ocr", "mineru_cloud_language",
		"odl_markdown_with_html", "paddleocr_vl_use_seal_recognition", "paddleocr_vl_use_chart_recognition",
		"paddleocr_vl_cloud_use_seal_recognition", "paddleocr_vl_cloud_use_chart_recognition":
		return true
	}
	return false
}
