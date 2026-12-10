package db

// ExplorationQueryStore is the read boundary for the exploration UI. It borrows
// the existing pool and queries; execution and mutation methods are not exposed.
type ExplorationQueryStore interface {
	FindingLineage(int64) ([]*Node, []Edge, error)
	Frontier(int) ([]*Node, error)
	ListByKind(string, int) ([]*Node, error)
	ListByKindPage(string, int64, int) ([]*Node, bool, error)
	Nodes(int) ([]*Node, error)
	Edges(int) ([]Edge, error)
	Sources() ([]ExplorationQuerySource, error)
	NodesPage(NodeFilter, int, int) ([]*Node, int, error)
	EdgesTouching([]int64) ([]Edge, error)
	NodesByIDs([]int64) ([]*Node, error)
	NodeAssets([]int64) (map[int64][]int64, error)
	ActivityList(*int64, int64, int) ([]Activity, int64, error)
	ActivityListWithSources(int64, int64, int) ([]Activity, int64, error)
	CurrentMainSeg() (int, error)
	GetNodeWithSources(int64) (*Node, error)
	ActivityMaxID() (int64, error)
	ActivityPageForTerminalIntent(int64, int64, int) ([]Activity, bool, error)
	ActivityPage(ActivitySessionFilter, int64, int) ([]Activity, bool, error)
	ActivityDetailWithSources(int64) (string, error)
	TokenStatsByWorker() ([]TokenUsage, error)
	TokenStatsBySession() ([]SessionTokenUsage, error)
	TokenTotal() (TokenUsage, error)
	ListMainSessions() ([]MainSession, error)
}

type ExplorationQuerySource struct {
	Description string
	TaskID      int64
	Store       ExplorationQueryStore
}
type explorationQueryStore struct{ *ExplorationStore }

func NewExplorationQueryStoreWithDB(d *DB, id int64) ExplorationQueryStore {
	return &explorationQueryStore{d.Exploration(id)}
}
func (s *explorationQueryStore) Sources() ([]ExplorationQuerySource, error) {
	sources, err := s.DirectSourceStores()
	if err != nil {
		return nil, err
	}
	out := make([]ExplorationQuerySource, 0, len(sources))
	for _, source := range sources {
		out = append(out, ExplorationQuerySource{Description: source.Task.Description, TaskID: source.Task.TaskID, Store: &explorationQueryStore{source.Store}})
	}
	return out, nil
}
