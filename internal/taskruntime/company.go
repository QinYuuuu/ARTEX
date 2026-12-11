package taskruntime

// CommitCompanyDeletion orders persistence and live association publication with
// task creation. The component supplies the Store operation; this runtime owns
// the shared lock and publishes only after that operation succeeds.
func (r *Registry) CommitCompanyDeletion(id int64, commit func() (int64, error)) (int64, error) {
	defer r.LockCompanyChange()()
	assetsDeleted, err := commit()
	if err != nil {
		return 0, err
	}
	r.Write(func(tasks Writer) {
		for _, task := range tasks.List() {
			task.UpdateCompanyIDs(func(ids []int64) []int64 {
				remaining := make([]int64, 0, len(ids))
				for _, companyID := range ids {
					if companyID != id {
						remaining = append(remaining, companyID)
					}
				}
				return remaining
			})
		}
	})
	return assetsDeleted, nil
}
