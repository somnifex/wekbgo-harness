package service

import (
	"context"
	"strconv"
	"strings"

	werrors "github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/infrastructure/chunker"
	"github.com/somnifex/wekbgo/internal/infrastructure/docparser"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/types"
)

const xlsxFirstRowAsHeaderOverride = "xlsx_first_row_as_header"

func applyParserRuleOverrides(
	overrides map[string]string,
	config types.ChunkingConfig,
	fileType string,
) {
	fileType = normalizeParserFileType(fileType)
	if fileType != "xlsx" && fileType != "xls" && fileType != "et" && fileType != "ods" {
		return
	}
	rule := config.ResolveParserEngineRule(fileType)
	if rule == nil || rule.XLSXFirstRowAsHeader == nil {
		return
	}
	engine := strings.TrimSpace(rule.Engine)
	if engine != "" && engine != "builtin" {
		return
	}
	overrides[xlsxFirstRowAsHeaderOverride] = strconv.FormatBool(*rule.XLSXFirstRowAsHeader)
}

func normalizeParserFileType(fileType string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(fileType)), ".")
}

// ResolveProcessConfig merges KB defaults with per-upload overrides for the parse pipeline.
func ResolveProcessConfig(kb *types.KnowledgeBase, overrides *types.KnowledgeProcessOverrides) types.EffectiveProcessConfig {
	imageCfg := kb.ImageProcessingConfig
	eff := types.EffectiveProcessConfig{
		SummaryEnabled:           true,
		ChunkingConfig:           kb.ChunkingConfig,
		EnableMultimodel:         kb.IsMultimodalEnabled(),
		VLMConfig:                kb.VLMConfig,
		ASRConfig:                kb.ASRConfig,
		QuestionGenerationConfig: defaultQuestionGenerationConfig(kb),
		GraphEnabled:             kb.IsGraphEnabled(),
		ExtractConfig:            derefExtractConfig(kb.ExtractConfig),
		ImageAttrsEnabled:        imageCfg.ImageAttrsEnabled,
		ImageVectorEnabled:       imageCfg.ImageVectorEnabled,
		ImageActions:             types.ResolveImageActions(imageCfg.ImageActions),
		ImagePipelineID:          types.ResolveImagePipelineID(&imageCfg),
		ImagePipelineParams:      imageCfg.ImagePipelineParams,
	}
	if overrides == nil {
		return eff
	}
	if overrides.SummaryEnabled != nil {
		eff.SummaryEnabled = *overrides.SummaryEnabled
	}

	if overrides.ChunkingConfig != nil {
		eff.ChunkingConfig = mergeChunkingConfig(eff.ChunkingConfig, overrides.ChunkingConfig)
	}
	if overrides.ParserEngineRules != nil {
		eff.ChunkingConfig.ParserEngineRules = overrides.ParserEngineRules
	}
	if overrides.EnableMultimodel != nil {
		eff.EnableMultimodel = *overrides.EnableMultimodel
	}
	eff.VLMConfig = mergeVLMConfig(eff.VLMConfig, overrides.VLMConfig)
	eff.ASRConfig = mergeASRConfig(eff.ASRConfig, overrides.ASRConfig)
	eff.QuestionGenerationConfig = mergeQuestionGenerationConfig(eff.QuestionGenerationConfig, overrides.QuestionGenerationConfig)
	eff.QuestionGenerationConfig.ModelID = strings.TrimSpace(eff.QuestionGenerationConfig.ModelID)
	if overrides.EnableMultimodel == nil && overrides.VLMConfig != nil && overrides.VLMConfig.Enabled != nil {
		eff.EnableMultimodel = eff.VLMConfig.IsEnabled()
	}
	if overrides.GraphEnabled != nil {
		eff.GraphEnabled = *overrides.GraphEnabled
	}
	if overrides.ImageAttrsEnabled != nil {
		eff.ImageAttrsEnabled = *overrides.ImageAttrsEnabled
		if overrides.ImagePipelineID == nil {
			// Legacy document overrides still select a pipeline. Parameters
			// belong to the selected pipeline and cannot follow a switch.
			id := types.ImagePipelineIDFor(eff.ImageAttrsEnabled)
			if id != eff.ImagePipelineID {
				eff.ImagePipelineParams = nil
			}
			eff.ImagePipelineID = id
		}
	}
	if overrides.ImagePipelineID != nil {
		// The pick and its params travel as one unit: params keyed for one
		// pipeline say nothing to another, so an id without its params would
		// silently run the new pipeline on the old pipeline's switches — and
		// the params are also where every setting of that pipeline lives,
		// including the ones the run reads from this layer.
		eff.ImagePipelineID = types.NormalizeImagePipelineID(*overrides.ImagePipelineID)
		eff.ImagePipelineParams = overrides.ImagePipelineParams
		// The explicit pick also decides the legacy switch, so the fallback
		// path and the run agree on which pipeline this document asked for.
		eff.ImageAttrsEnabled = eff.ImagePipelineID == types.ImagePipelineSmartOCR
	}
	if overrides.ImageVectorEnabled != nil {
		eff.ImageVectorEnabled = *overrides.ImageVectorEnabled
	}
	if overrides.ImageActions != nil {
		base := eff.ImageActions
		// Same rule as types.MergeImageActions: the OCR clause is a unit keyed
		// on a non-empty On. OnUnobserved is a plain bool, so an override that
		// omits On cannot tell "false" from "unset" and is ignored rather than
		// flipping the conservative default.
		if len(overrides.ImageActions.OCR.On) > 0 {
			base.OCR = overrides.ImageActions.OCR
		}
		eff.ImageActions = base
	}
	if overrides.ExtractConfig != nil {
		eff.ExtractConfig = mergeExtractConfig(eff.ExtractConfig, overrides.ExtractConfig)
	}

	// Match KnowledgeBase.IsGraphEnabled: graph fan-out requires extract to be on.
	eff.GraphEnabled = eff.GraphEnabled && eff.ExtractConfig.Enabled

	return eff
}

func compatibleImageOnly(eff types.EffectiveProcessConfig, ft string) bool {
	ft = normalizeFileExtension(ft)
	return !eff.EnableMultimodel && (ft == "png" || ft == "jpeg" || ft == "jpg") && eff.ChunkingConfig.ResolveParserEngine(ft) == docparser.MinerUCompatibleEngineName
}

// validateDefaultFileImportRequirements enforces the VLM/ASR prerequisites that
// ValidateProcessOverrides would otherwise cover, for imports that ship no
// per-import overrides and therefore fall back to the KB defaults.
func validateDefaultFileImportRequirements(
	ctx context.Context,
	kb *types.KnowledgeBase,
	eff types.EffectiveProcessConfig,
	fileType string,
) error {
	fileType = normalizeFileExtension(fileType)
	if IsImageType(fileType) && !compatibleImageOnly(eff, fileType) && (!eff.EnableMultimodel || !eff.VLMConfig.IsEnabled()) {
		logger.Error(ctx, "VLM model is not configured")
		return werrors.NewImportPrerequisiteError("上传图片文件需要设置VLM模型")
	}
	if IsAudioType(fileType) && !kb.ASRConfig.IsASREnabled() {
		logger.Error(ctx, "ASR model is not configured")
		return werrors.NewImportPrerequisiteError("上传音频文件需要设置ASR语音识别模型")
	}
	return nil
}

// resolveFileImportProcessConfig is the single gate every file import passes
// through: it rejects unsupported extensions, enforces the VLM/ASR
// prerequisites for the resolved type, and returns the effective processing
// config for task enqueue. Persisting overrides onto the knowledge record stays
// with the caller, which owns the record's lifecycle.
func resolveFileImportProcessConfig(
	ctx context.Context,
	kb *types.KnowledgeBase,
	fileType string,
	processOverrides *types.KnowledgeProcessOverrides,
	enableMultimodel *bool,
) (types.EffectiveProcessConfig, error) {
	if err := validateImportFileType(fileType); err != nil {
		return types.EffectiveProcessConfig{}, err
	}

	if err := validateDocumentSettings(kb, processOverrides); err != nil {
		return types.EffectiveProcessConfig{}, err
	}
	eff := ResolveProcessConfig(kb, processOverrides)
	if enableMultimodel != nil && (processOverrides == nil || processOverrides.EnableMultimodel == nil) {
		eff.EnableMultimodel = *enableMultimodel
	}

	if processOverrides != nil {
		if err := validateEffectiveProcessOverrides(eff, []string{fileType}); err != nil {
			return eff, err
		}
	} else if err := validateDefaultFileImportRequirements(ctx, kb, eff, fileType); err != nil {
		return eff, err
	}

	return eff, nil
}

// ValidateProcessOverrides validates batch overrides against file types in the upload.
func ValidateProcessOverrides(
	ctx context.Context,
	kb *types.KnowledgeBase,
	overrides *types.KnowledgeProcessOverrides,
	fileTypes []string,
) error {
	if overrides == nil {
		return nil
	}
	if err := ValidateNewProcessSettings(overrides); err != nil {
		return err
	}
	if err := validateDocumentSettings(kb, overrides); err != nil {
		return err
	}
	return validateEffectiveProcessOverrides(ResolveProcessConfig(kb, overrides), fileTypes)
}

// Validate the final config, including the legacy enableMultimodel argument
// applied by upload and reparse callers, before persisting or enqueueing it.
func validateEffectiveProcessOverrides(eff types.EffectiveProcessConfig, fileTypes []string) error {
	hasImage := false
	hasAudio := false
	for _, ft := range fileTypes {
		if IsImageType(ft) && !compatibleImageOnly(eff, ft) {
			hasImage = true
		}
		if IsAudioType(ft) {
			hasAudio = true
		}
	}

	if hasImage {
		if !eff.EnableMultimodel || !eff.VLMConfig.IsEnabled() {
			return werrors.NewImportPrerequisiteError("上传图片文件需要设置VLM模型")
		}
	}

	if hasAudio && !eff.ASRConfig.IsASREnabled() {
		return werrors.NewImportPrerequisiteError("上传音频文件需要设置ASR语音识别模型")
	}

	if err := types.ValidateEffectiveProcessPromptInstructions(eff); err != nil {
		return werrors.NewBadRequestError(err.Error())
	}
	if eff.EnableMultimodel {
		if err := ValidateImagePipelineParams(eff.ImagePipelineID, eff.ImagePipelineParams); err != nil {
			return werrors.NewBadRequestError(err.Error())
		}
	}

	return nil
}

// ApplyKnowledgeProcessOverrides validates optional overrides, persists them on the
// knowledge record, and returns the effective config for task enqueue.
func ApplyKnowledgeProcessOverrides(
	ctx context.Context,
	kb *types.KnowledgeBase,
	knowledge *types.Knowledge,
	processOverrides *types.KnowledgeProcessOverrides,
	fileTypes []string,
	enableMultimodel *bool,
) (types.EffectiveProcessConfig, error) {
	if err := validateDocumentSettings(kb, processOverrides); err != nil {
		return types.EffectiveProcessConfig{}, err
	}
	eff := ResolveProcessConfig(kb, processOverrides)
	if enableMultimodel != nil && (processOverrides == nil || processOverrides.EnableMultimodel == nil) {
		eff.EnableMultimodel = *enableMultimodel
	}
	if processOverrides == nil {
		return eff, nil
	}
	if err := ValidateNewProcessSettings(processOverrides); err != nil {
		return eff, err
	}
	if err := validateEffectiveProcessOverrides(eff, fileTypes); err != nil {
		return eff, err
	}
	if err := knowledge.SetProcessOverrides(processOverrides); err != nil {
		return eff, err
	}
	return eff, nil
}

// reparseFileTypes derives the file types used to validate overrides on reparse.
// Manual knowledge has no file; URL imports validate as html.
func reparseFileTypes(k *types.Knowledge) []string {
	if k == nil || k.IsManual() {
		return nil
	}
	if k.Type == "url" {
		return []string{"html"}
	}
	ft := k.FileType
	if ft == "" && k.FileName != "" {
		ft = getFileType(k.FileName)
	}
	if ft == "" {
		return nil
	}
	return []string{ft}
}

func defaultQuestionGenerationConfig(kb *types.KnowledgeBase) types.QuestionGenerationConfig {
	var config types.QuestionGenerationConfig
	if kb == nil {
		return config
	}
	if kb.QuestionGenerationConfig != nil {
		config = *kb.QuestionGenerationConfig
	}
	config.ModelID = strings.TrimSpace(config.ModelID)
	if config.ModelID == "" {
		config.ModelID = strings.TrimSpace(kb.SummaryModelID)
	}
	return config
}

func derefExtractConfig(cfg *types.ExtractConfig) types.ExtractConfig {
	if cfg == nil {
		return types.ExtractConfig{}
	}
	return *cfg
}

func mergeChunkingConfig(result types.ChunkingConfig, override *types.ChunkingConfigOverride) types.ChunkingConfig {
	if override == nil {
		return result
	}
	if override.ChunkSize != nil {
		result.ChunkSize = *override.ChunkSize
	}
	if override.ChunkOverlap != nil {
		result.ChunkOverlap = *override.ChunkOverlap
		// The splitter treats two unset values as a request for both defaults.
		if result.ChunkSize <= 0 && result.ChunkOverlap == 0 {
			result.ChunkSize = chunker.DefaultChunkSize
		}
	}
	if override.Separators != nil {
		result.Separators = *override.Separators
	}
	if override.ParserEngineRules != nil {
		result.ParserEngineRules = *override.ParserEngineRules
	}
	if override.EnableParentChild != nil {
		result.EnableParentChild = *override.EnableParentChild
	}
	if override.ParentChunkSize != nil {
		result.ParentChunkSize = *override.ParentChunkSize
	}
	if override.ChildChunkSize != nil {
		result.ChildChunkSize = *override.ChildChunkSize
	}
	if override.Strategy != nil {
		result.Strategy = *override.Strategy
	}
	if override.TokenLimit != nil {
		result.TokenLimit = *override.TokenLimit
	}
	if override.Languages != nil {
		result.Languages = *override.Languages
	}
	if override.TableMetadataInstructions != nil {
		result.TableMetadataInstructions = *override.TableMetadataInstructions
	}
	return result
}

func mergeExtractConfig(result types.ExtractConfig, override *types.ExtractConfigOverride) types.ExtractConfig {
	if override == nil {
		return result
	}
	if override.Enabled != nil {
		result.Enabled = *override.Enabled
	}
	if override.Text != nil {
		result.Text = *override.Text
	}
	if override.Tags != nil {
		result.Tags = *override.Tags
	}
	if override.Nodes != nil {
		result.Nodes = *override.Nodes
	}
	if override.Relations != nil {
		result.Relations = *override.Relations
	}
	if override.CustomInstructions != nil {
		result.CustomInstructions = *override.CustomInstructions
	}
	return result
}

func mergeVLMConfig(result types.VLMConfig, override *types.VLMConfigOverride) types.VLMConfig {
	if override == nil {
		return result
	}
	if override.Enabled != nil {
		result.Enabled = *override.Enabled
	}
	if override.ModelID != nil {
		result.ModelID = *override.ModelID
	}
	if override.DescriptionLanguage != nil {
		result.DescriptionLanguage = *override.DescriptionLanguage
	}
	if override.CustomInstructions != nil {
		result.CustomInstructions = *override.CustomInstructions
	}
	return result
}

func mergeASRConfig(result types.ASRConfig, override *types.ASRConfigOverride) types.ASRConfig {
	if override == nil {
		return result
	}
	if override.Enabled != nil {
		result.Enabled = *override.Enabled
	}
	if override.ModelID != nil {
		result.ModelID = *override.ModelID
	}
	if override.Language != nil {
		result.Language = *override.Language
	}
	return result
}

func mergeQuestionGenerationConfig(result types.QuestionGenerationConfig, override *types.QuestionGenerationConfigOverride) types.QuestionGenerationConfig {
	if override == nil {
		return result
	}
	if override.ModelID != nil {
		result.ModelID = *override.ModelID
	}
	if override.Enabled != nil {
		result.Enabled = *override.Enabled
	}
	if override.QuestionCount != nil {
		result.QuestionCount = *override.QuestionCount
	}
	if override.CustomInstructions != nil {
		result.CustomInstructions = *override.CustomInstructions
	}
	return result
}

// Apply system settings, then file rules, then validated document choices.
func MergeParserEngineOverrides(system, document map[string]string, cc types.ChunkingConfig, fileType string) (map[string]string, error) {
	out := make(map[string]string, len(system)+len(document))
	for key, value := range system {
		out[key] = value
	}
	applyParserRuleOverrides(out, cc, fileType)
	for key, value := range document {
		if !types.IsDocumentParserOption(key) {
			return nil, werrors.NewBadRequestError("文档解析选项无效")
		}
		out[key] = value
	}
	return out, nil
}

// ValidateChunkSize is for newly supplied values. Existing records are bounded
// by the splitter at execution time, without rewriting their stored settings.
func ValidateChunkSize(size int) error {
	if size != 0 && (size < 100 || size > 10000) {
		return werrors.NewBadRequestError("分块大小应为 100 到 10000，或使用默认值 0")
	}
	return nil
}

func ValidateNewProcessSettings(o *types.KnowledgeProcessOverrides) error {
	if o == nil {
		return nil
	}
	if c := o.ChunkingConfig; c != nil && c.ChunkSize != nil {
		if err := ValidateChunkSize(*c.ChunkSize); err != nil {
			return err
		}
	}
	_, err := MergeParserEngineOverrides(nil, o.ParserEngineOverrides, types.ChunkingConfig{}, "")
	return err
}

func validateDocumentSettings(kb *types.KnowledgeBase, o *types.KnowledgeProcessOverrides) error {
	if o == nil {
		return nil
	}
	if _, err := MergeParserEngineOverrides(nil, o.ParserEngineOverrides, kb.ChunkingConfig, ""); err != nil {
		return err
	}
	if err := docparser.ValidateParserEngineRules(o.ParserEngineRules); err != nil {
		return werrors.NewBadRequestError(err.Error())
	}
	if c := o.ChunkingConfig; c != nil && c.ParserEngineRules != nil {
		if err := docparser.ValidateParserEngineRules(*c.ParserEngineRules); err != nil {
			return werrors.NewBadRequestError(err.Error())
		}
	}
	if v := o.VLMConfig; v != nil && v.ModelID != nil && strings.TrimSpace(*v.ModelID) != "" && strings.TrimSpace(*v.ModelID) != kb.VLMConfig.ModelID {
		return werrors.NewBadRequestError("视觉模型未绑定当前知识库")
	}
	return nil
}

func (s *knowledgeService) validateImageModel(ctx context.Context, kb *types.KnowledgeBase, eff types.EffectiveProcessConfig, fileType string) error {
	if !IsImageType(normalizeFileExtension(fileType)) || compatibleImageOnly(eff, fileType) {
		return nil
	}
	if !eff.EnableMultimodel || !eff.VLMConfig.IsEnabled() || !kb.VLMConfig.IsEnabled() || kb.VLMConfig.ModelID != eff.VLMConfig.ModelID {
		return werrors.NewImportPrerequisiteError("上传图片需要启用知识库绑定的视觉模型")
	}
	return (KBModelBindings{Vision: &eff.VLMConfig}).Validate(ctx, s.modelService)
}

func resolveStoredProcessConfig(kb *types.KnowledgeBase, k *types.Knowledge) (types.EffectiveProcessConfig, error) {
	o, err := k.ProcessOverrides()
	if err != nil {
		return types.EffectiveProcessConfig{}, werrors.NewBadRequestError("文档处理配置无效")
	}
	if err := validateDocumentSettings(kb, o); err != nil {
		return types.EffectiveProcessConfig{}, err
	}
	eff := ResolveProcessConfig(kb, o)
	return eff, validateEffectiveProcessOverrides(eff, reparseFileTypes(k))
}

func storedParserOptions(k *types.Knowledge, system map[string]string, cc types.ChunkingConfig, fileType string) (map[string]string, error) {
	o, err := k.ProcessOverrides()
	if err != nil {
		return nil, werrors.NewBadRequestError("文档处理配置无效")
	}
	var document map[string]string
	if o != nil {
		document = o.ParserEngineOverrides
	}
	return MergeParserEngineOverrides(system, document, cc, fileType)
}
