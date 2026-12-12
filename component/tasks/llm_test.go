package tasks

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestUpdateLLMValidationAndMapping(t *testing.T) {
	runtime := mockruntime.NewMockLegacyTaskRuntime(t)
	profiles := mockdb.NewMockLLMStore(t)
	registry := registryWithTask(t, "7")
	s := &service{runtime: runtime, registry: registry, profiles: profiles}
	ids := []int64{8, 2}
	active := int64(2)
	mock.InOrder(
		profiles.EXPECT().ProfileByID(int64(8)).Return(&db.LLMProfile{APIKey: " key "}, nil).Once(),
		profiles.EXPECT().ProfileByID(int64(2)).Return(&db.LLMProfile{APIKey: "key"}, nil).Once(),
		runtime.EXPECT().ReplaceLLM(t.Context(), "7", ids, active).Return(dto.TaskLLMUpdateResult{
			ID: "7", LLMProfileIDs: ids, ReopenedIntents: 2,
		}, nil).Once(),
	)
	out, err := s.UpdateLLM(t.Context(), "7", dto.TaskLLMPatch{LLMProfileIDs: ids, ActiveLLMProfileID: &active})
	require.NoError(t, err)
	require.Equal(t, []int64{8, 2}, out.LLMProfileIDs)
	require.EqualValues(t, 2, out.ReopenedIntents)

	// Clearing the chain needs no profile lookup.
	runtime.EXPECT().ReplaceLLM(t.Context(), "7", []int64(nil), int64(0)).Return(dto.TaskLLMUpdateResult{}, errors.New("replace failed")).Once()
	_, err = s.UpdateLLM(t.Context(), "7", dto.TaskLLMPatch{})
	require.Equal(t, apperrors.New(apperrors.Invalid, "replace failed"), err)
}

func TestUpdateLLMRejectsInvalidProfilesBeforeReplacement(t *testing.T) {
	const invalid = "LLM 配置 id 无效或重复"
	const unavailable = "LLM 配置 #3 不存在或未设置 API Key"
	for _, tc := range []struct {
		name    string
		ids     []int64
		profile *db.LLMProfile
		failure error
		want    string
	}{
		{"zero", []int64{0}, nil, nil, invalid},
		{"negative", []int64{-1}, nil, nil, invalid},
		{"duplicate", []int64{3, 3}, &db.LLMProfile{APIKey: "key"}, nil, invalid},
		{"missing before invalid id", []int64{3, 0}, nil, nil, unavailable},
		{"empty key", []int64{3}, &db.LLMProfile{}, nil, unavailable},
		{"blank key", []int64{3}, &db.LLMProfile{APIKey: " \t\n "}, nil, unavailable},
		{"lookup failure", []int64{3}, &db.LLMProfile{APIKey: "key"}, errors.New("read failed"), unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profiles := mockdb.NewMockLLMStore(t)
			if tc.ids[0] > 0 {
				profiles.EXPECT().ProfileByID(tc.ids[0]).Return(tc.profile, tc.failure).Once()
			}
			s := &service{profiles: profiles, registry: registryWithTask(t, "7")}
			_, err := s.UpdateLLM(t.Context(), "7", dto.TaskLLMPatch{LLMProfileIDs: tc.ids})
			require.Equal(t, apperrors.New(apperrors.Invalid, tc.want), err)
		})
	}
}

func TestUpdateLLMChecksTaskBeforeProfiles(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().Exists("missing").Return(false).Once()
	registry.EXPECT().Exists("7").Return(true).Once()
	s := &service{registry: registry}
	patch := dto.TaskLLMPatch{LLMProfileIDs: []int64{3}}
	_, err := s.UpdateLLM(t.Context(), "missing", patch)
	require.Equal(t, apperrors.New(apperrors.NotFound, "task not found"), err)
	_, err = s.UpdateLLM(t.Context(), "7", patch)
	require.Equal(t, apperrors.New(apperrors.Invalid, "LLM 配置 #3 不存在或未设置 API Key"), err)
}

func TestLLMResolution(t *testing.T) {
	runtime := mockruntime.NewMockLegacyTaskRuntime(t)
	registry := registryWithTask(t, "7")
	runtime.EXPECT().ResolveLLM("7").Return(dto.TaskLLMRoles{MainAgent: dto.TaskLLMResolution{Source: "global_profile", Available: true}}, nil).Once()
	s := &service{runtime: runtime, registry: registry}
	out, err := s.LLMResolution(t.Context(), "7")
	require.NoError(t, err)
	require.Equal(t, "global_profile", out.MainAgent.Source)
	require.True(t, out.MainAgent.Available)
}
