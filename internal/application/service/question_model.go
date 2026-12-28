package service

import (
	"context"
	"strings"

	werrors "github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
)

func ValidateQuestionGenerationModel(
	ctx context.Context, models interfaces.ModelService, id string,
) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", nil
	}
	if models == nil {
		return "", werrors.NewBadRequestError("question model service is unavailable")
	}
	model, err := models.GetModelByID(ctx, id)
	if err != nil || model == nil || model.Type != types.ModelTypeKnowledgeQA ||
		model.Status != types.ModelStatusActive {
		return "", werrors.NewBadRequestError("question model must be an active chat model")
	}
	return id, nil
}

func resolveQuestionGenerationModel(
	ctx context.Context, models interfaces.ModelService,
	kb *types.KnowledgeBase, overrides *types.KnowledgeProcessOverrides,
) (string, error) {
	id := ResolveProcessConfig(kb, overrides).QuestionGenerationConfig.ModelID
	explicit := kb.QuestionGenerationConfig != nil && strings.TrimSpace(kb.QuestionGenerationConfig.ModelID) != ""
	if overrides != nil && overrides.QuestionGenerationConfig != nil {
		if requested := overrides.QuestionGenerationConfig.ModelID; requested != nil {
			explicit = strings.TrimSpace(*requested) != ""
		}
	}
	if !explicit {
		return id, nil
	}
	return ValidateQuestionGenerationModel(ctx, models, id)
}
