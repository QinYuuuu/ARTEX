package db

import (
	"errors"
	"testing"
)

func TestTaskStoreUninitialized(t *testing.T) {
	store := NewTaskStoreWithDB(nil)
	checks := map[string]func() error{
		"read": func() error {
			_, err := store.GetTask(1)
			return err
		},
		"list": func() error {
			_, err := store.ListTasks()
			return err
		},
		"create transaction": func() error {
			_, err := store.CreateTaskWithOptions("fixture", "fixture", TaskCreateOptions{})
			return err
		},
		"update": func() error {
			return store.SetPaused(1, true)
		},
		"admission": func() error {
			_, err := store.ApplyTaskAdmission(1, "running", false, "", false, "pending")
			return err
		},
		"delete transaction": func() error {
			_, err := store.DeleteTaskCascadePrepared(1, true, true, true, func(TaskDeletePreparation) error {
				t.Error("delete preparation ran without a database")
				return nil
			})
			return err
		},
	}
	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			if err := check(); !errors.Is(err, ErrDBUninitialized) {
				t.Fatalf("error = %v, want ErrDBUninitialized", err)
			}
		})
	}
}
