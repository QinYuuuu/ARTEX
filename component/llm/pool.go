package llm

import (
	"context"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/common/dto"
)

func (s *service) Pool(ctx context.Context) (dto.LLMPoolStatus, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.LLMPoolStatus{}, err
	}
	out := dto.LLMPoolStatus{Chain: []dto.LLMPoolMemberStatus{}}
	out.Enabled = s.settings.GetBool("llm_pool_enabled", false)
	out.BindFallback = s.settings.GetBool("llm_pool_bind_fallback", false)
	all, err := s.store.ListProfiles()
	// Preserve best-effort status: a failed list still reports the switches.
	if err != nil {
		return out, nil
	}
	health := s.models.HealthSnapshot()
	now := time.Now()
	for _, p := range all {
		st := health[p.ID]
		m := dto.LLMPoolMemberStatus{ProfileID: strconv.FormatInt(p.ID, 10), Name: p.Name, Model: p.Model, Format: p.Format,
			Priority: p.Priority, Active: p.IsDefault, Excluded: p.PoolExclude, State: "ok", Fails: st.Fails, Trips: st.Trips, LastError: st.LastError}
		if st.OpenUntil.After(time.Now()) {
			m.State = "tripped"
			m.CooldownSecs = int(st.OpenUntil.Sub(now).Seconds()) + 1
		} else if st.Fails > 0 {
			m.State = "degraded"
		}
		if !st.LastAt.IsZero() {
			m.LastAt = st.LastAt.Format(time.RFC3339)
		}
		out.Chain = append(out.Chain, m)
	}
	sortPoolStatus(out.Chain)
	return out, nil
}

func (s *service) ResetPool(ctx context.Context, id int64) (dto.LLMPoolStatus, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.LLMPoolStatus{}, err
	}
	if id > 0 {
		s.models.ResetHealth(id)
	} else {
		for id := range s.models.HealthSnapshot() {
			s.models.ResetHealth(id)
		}
	}
	return s.Pool(ctx)
}

func sortPoolStatus(in []dto.LLMPoolMemberStatus) {
	for i := 1; i < len(in); i++ {
		for j := i; j > 0 && poolLess(in[j], in[j-1]); j-- {
			in[j], in[j-1] = in[j-1], in[j]
		}
	}
}

func poolLess(a, b dto.LLMPoolMemberStatus) bool {
	if a.Active != b.Active {
		return a.Active
	}
	return a.Priority > b.Priority
}
