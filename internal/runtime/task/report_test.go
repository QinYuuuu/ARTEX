package task

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestReportSourceSelection(t *testing.T) {
	var registry Registry
	registry.Write(func(tasks Writer) {
		tasks.Put(fixtureHandle("7"))
		tasks.Put(fixtureHandle("8"))
		tasks.SetActive("7")
	})
	for _, id := range []string{"", "active", "7"} {
		source, ok := registry.ReportSource(id)
		require.True(t, ok)
		require.Equal(t, "7", source.Description)
	}
	for _, id := range []string{"missing", " 7 ", "007", "ACTIVE"} {
		source, ok := registry.ReportSource(id)
		require.False(t, ok)
		require.Zero(t, source)
	}
	registry.Write(func(tasks Writer) { tasks.SetActive("") })
	for _, id := range []string{"", "active"} {
		_, ok := registry.ReportSource(id)
		require.False(t, ok)
	}
	source, ok := registry.ReportSource("8")
	require.True(t, ok)
	require.Equal(t, "8", source.Description)
}

type reportHandle struct {
	fixtureHandle
	read func() dto.TaskReportSource
}

func (h reportHandle) ReportSource() dto.TaskReportSource { return h.read() }

func TestReportSourceRetainsSelectedHandleDuringSwitch(t *testing.T) {
	var registry Registry
	first := dto.TaskReportSource{Description: "first", Goal: "original", ExplorationID: 17}
	reading, resume := make(chan struct{}), make(chan struct{})
	registry.Write(func(tasks Writer) {
		tasks.Put(reportHandle{fixtureHandle: "7", read: func() dto.TaskReportSource {
			close(reading)
			<-resume
			return first
		}})
		tasks.Put(fixtureHandle("8"))
		tasks.SetActive("7")
	})
	done := make(chan dto.TaskReportSource, 1)
	go func() {
		source, _ := registry.ReportSource("active")
		done <- source
	}()
	<-reading
	if !registry.mu.TryLock() {
		close(resume)
		t.Fatal("reading the selected task must not block a selection change")
	}
	registry.mu.Unlock()
	switched := registry.SelectActive("8")
	close(resume)
	require.True(t, switched)
	require.Equal(t, first, <-done)
	next, ok := registry.ReportSource("")
	require.True(t, ok)
	require.Equal(t, "8", next.Description)
}
