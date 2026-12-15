package db_test

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/tests"
	database "github.com/Autumn-27/artex/db"
)

func TestTaskTemplateStoreUninitialized(t *testing.T) {
	store := database.NewTaskTemplateStoreWithDB(nil)
	input := database.TaskTemplateInput{Name: "template", Description: "description", Goal: "goal"}
	checks := map[string]func() error{
		"create": func() error {
			_, err := store.CreateTaskTemplate(input)
			return err
		},
		"list": func() error {
			_, err := store.ListTaskTemplates()
			return err
		},
		"get": func() error {
			_, err := store.GetTaskTemplate(1)
			return err
		},
		"update": func() error {
			_, err := store.UpdateTaskTemplate(1, input)
			return err
		},
		"patch": func() error {
			_, err := store.PatchTaskTemplate(1, database.TaskTemplatePatch{Goal: &input.Goal})
			return err
		},
		"delete": func() error {
			_, err := store.DeleteTaskTemplate(1)
			return err
		},
	}
	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			if err := check(); !errors.Is(err, database.ErrDBUninitialized) {
				t.Fatalf("error = %v, want database.ErrDBUninitialized", err)
			}
		})
	}
}

func TestTaskTemplateCRUDAndNormalizedUniqueness(t *testing.T) {
	d := tests.InitTestDB(t)
	store := database.NewTaskTemplateStoreWithDB(d)

	suffix := time.Now().UnixNano()
	name := fmt.Sprintf("Template %d", suffix)
	created, err := store.CreateTaskTemplate(database.TaskTemplateInput{
		Name:        "  " + strings.ReplaceAll(name, " ", "   ") + "  ",
		Description: "  initial description  ",
		Goal:        "  initial goal  ",
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.Name != name || created.Description != "initial description" || created.Goal != "initial goal" {
		t.Fatalf("template was not normalized: %+v", created)
	}
	if created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() || created.InterceptRules == nil {
		t.Fatalf("missing database defaults or empty rules array: %+v", created)
	}

	if _, err := store.CreateTaskTemplate(database.TaskTemplateInput{
		Name: strings.ToUpper(name), Description: "duplicate", Goal: "duplicate",
	}); !errors.Is(err, database.ErrTaskTemplateNameConflict) {
		t.Fatalf("duplicate create error = %v, want %v", err, database.ErrTaskTemplateNameConflict)
	}

	got, err := store.GetTaskTemplate(created.ID)
	if err != nil || got == nil || got.Name != name {
		t.Fatalf("GetTaskTemplate = %+v, %v", got, err)
	}
	listed, err := store.ListTaskTemplates()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, template := range listed {
		if template.ID == created.ID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("created template %d missing from list", created.ID)
	}

	updatedName := name + " updated"
	updated, err := store.UpdateTaskTemplate(created.ID, database.TaskTemplateInput{
		Name: updatedName, Description: "new description", Goal: "new goal",
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != updatedName || updated.Description != "new description" || updated.Goal != "new goal" {
		t.Fatalf("unexpected updated template: %+v", updated)
	}

	if _, err := store.CreateTaskTemplate(database.TaskTemplateInput{Name: "", Description: "x", Goal: "y"}); !errors.Is(err, database.ErrTaskTemplateInvalid) {
		t.Fatalf("empty name error = %v, want %v", err, database.ErrTaskTemplateInvalid)
	}
	deleted, err := store.DeleteTaskTemplate(created.ID)
	if err != nil || !deleted {
		t.Fatalf("DeleteTaskTemplate = %v, %v", deleted, err)
	}
	deleted, err = store.DeleteTaskTemplate(created.ID)
	if err != nil || deleted {
		t.Fatalf("second DeleteTaskTemplate = %v, %v", deleted, err)
	}
	if got, err := store.GetTaskTemplate(created.ID); err != nil || got != nil {
		t.Fatalf("deleted template = %+v, %v", got, err)
	}
	if _, err := store.PatchTaskTemplate(created.ID, database.TaskTemplatePatch{Goal: &name}); !errors.Is(err, database.ErrTaskTemplateNotFound) {
		t.Fatalf("patch deleted template error = %v", err)
	}
}

func TestTaskTemplateOptionalFieldsAndJSON(t *testing.T) {
	d := tests.InitTestDB(t)
	store := database.NewTaskTemplateStoreWithDB(d)
	categories := database.NewTaskCategoryStoreWithDB(d)
	name := fmt.Sprintf("template-json-%d", time.Now().UnixNano())
	category, err := categories.Create(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	rules := []database.TaskInterceptRuleInput{{Enabled: true, Action: "block", Kind: "domain", Pattern: "example.test", Note: "引号 ' 和 \\\""}}
	created, err := store.CreateTaskTemplate(database.TaskTemplateInput{
		Name: name, Description: "description", Goal: "goal", CategoryID: &category.ID, InterceptRules: rules,
	})
	if err != nil {
		t.Fatal(err)
	}
	goal := "updated goal"
	updated, err := store.PatchTaskTemplate(created.ID, database.TaskTemplatePatch{Goal: &goal})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Goal != goal || updated.CategoryID == nil || *updated.CategoryID != category.ID || !reflect.DeepEqual(updated.InterceptRules, rules) {
		t.Fatalf("patch lost omitted fields or JSON content: %+v", updated)
	}
	cleared, err := store.PatchTaskTemplate(created.ID, database.TaskTemplatePatch{SetCategoryID: true, SetInterceptRules: true})
	if err != nil {
		t.Fatal(err)
	}
	if cleared.CategoryID != nil || cleared.InterceptRules == nil || len(cleared.InterceptRules) != 0 || cleared.Goal != goal {
		t.Fatalf("explicit clearing failed: %+v", cleared)
	}
	var storedRules string
	if err := d.BunDB.DB.QueryRow(`SELECT intercept_rules::text FROM task_templates WHERE id=$1`, created.ID).Scan(&storedRules); err != nil {
		t.Fatal(err)
	}
	if storedRules != "[]" {
		t.Fatalf("stored rules = %q, want []", storedRules)
	}
	// Existing JSON null rows must retain the prior empty-array API response.
	if _, err := d.BunDB.DB.Exec(`UPDATE task_templates SET intercept_rules='null'::jsonb WHERE id=$1`, created.ID); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.GetTaskTemplate(created.ID)
	if err != nil || loaded == nil || loaded.InterceptRules == nil || len(loaded.InterceptRules) != 0 {
		t.Fatalf("legacy rules = %+v, err = %v", loaded, err)
	}
	listed, err := store.ListTaskTemplates()
	if err != nil {
		t.Fatal(err)
	}
	for _, template := range listed {
		if template.ID == created.ID && (template.InterceptRules == nil || len(template.InterceptRules) != 0) {
			t.Fatalf("list returned invalid legacy rules: %+v", template)
		}
	}
}

func TestTaskTemplateDisjointPatchesCompose(t *testing.T) {
	d := tests.InitTestDB(t)
	store := database.NewTaskTemplateStoreWithDB(d)

	created, err := store.CreateTaskTemplate(database.TaskTemplateInput{
		Name:        fmt.Sprintf("Concurrent template %d", time.Now().UnixNano()),
		Description: "initial description",
		Goal:        "initial goal",
	})
	if err != nil {
		t.Fatal(err)
	}

	description := "description from concurrent patch"
	goal := "goal from concurrent patch"
	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, patch := range []database.TaskTemplatePatch{{Description: &description}, {Goal: &goal}} {
		patch := patch
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := store.PatchTaskTemplate(created.ID, patch)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	got, err := store.GetTaskTemplate(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Description != description || got.Goal != goal {
		t.Fatalf("disjoint patches lost an update: %+v", got)
	}
}
