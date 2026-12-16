package settings

import "github.com/Autumn-27/artex/db"

const (
	ConstraintsInjectPlannerKey = "constraints_inject_planner"
	ConstraintsInjectWorkerKey  = "constraints_inject_worker"
	AgentTrafficBindingKey      = "agent_traffic_binding"
	NoaCompactionKey            = "noa_compaction"
)

func InjectPlannerConstraints(store db.SettingsStore) bool {
	return store == nil || store.GetBool(ConstraintsInjectPlannerKey, true)
}

func InjectWorkerConstraints(store db.SettingsStore) bool {
	return store == nil || store.GetBool(ConstraintsInjectWorkerKey, true)
}

func FindingTrafficBindingEnabled(store db.SettingsStore) bool {
	return store != nil && store.GetBool(AgentTrafficBindingKey, false)
}

func NoaCompactionEnabled(store db.SettingsStore) bool {
	return store != nil && store.GetBool(NoaCompactionKey, false)
}
