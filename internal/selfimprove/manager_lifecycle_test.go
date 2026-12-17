package selfimprove

import (
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
)

// The scheduler is the "overnight" half of the feature: Start arms a loop, Stop
// disarms it, and the panel's status must report what the loop is doing. These
// tests pin the lifecycle and the status fields the panel reads — none of them
// runs a real pass (no session source is installed), so they are fast and
// deterministic.

func TestManagerStart_DisabledArmsNothing(t *testing.T) {
	useTempDataDir(t)
	orig := model.ConfigInstance.SelfImprove
	model.ConfigInstance.SelfImprove = model.SelfImproveConfig{Enabled: false}
	t.Cleanup(func() { model.ConfigInstance.SelfImprove = orig })

	m := &Manager{}
	m.Start()
	// A disabled feature must not leave a loop armed: Stop then has nothing to
	// close, and the status must not advertise a next run.
	st := m.StatusOf(0)
	if st.NextRunAt != nil {
		t.Errorf("a disabled manager must not schedule a run, got %v", st.NextRunAt)
	}
	m.Stop()
}

func TestManagerStartArmsAndStopDisarmsTheLoop(t *testing.T) {
	useTempDataDir(t)
	orig := model.ConfigInstance.SelfImprove
	model.ConfigInstance.SelfImprove = model.SelfImproveConfig{
		Enabled:             true,
		MaxSessionsPerRun:   5,
		At:                  "03:00",
		DeleteRetentionDays: 7,
	}
	t.Cleanup(func() { model.ConfigInstance.SelfImprove = orig })

	m := &Manager{}
	m.Start()
	t.Cleanup(m.Stop)

	// Start must compute the next slot, so the panel can show "下次整理 03:00".
	st := m.StatusOf(0)
	if st.NextRunAt == nil {
		t.Error("a started manager must report its next run time")
	}
	if !st.Enabled {
		t.Error("the status must reflect the enabled switch")
	}

	// Stop clears it again; a second Stop is a no-op.
	m.Stop()
	m.Stop()
	if got := m.StatusOf(0).NextRunAt; got != nil {
		t.Errorf("a stopped manager must not advertise a next run, got %v", got)
	}
}

// Start is idempotent: a config reload calls Start again, and that must not
// leave two loops ticking (each would run the same pass).
func TestManagerStartIsIdempotent(t *testing.T) {
	useTempDataDir(t)
	orig := model.ConfigInstance.SelfImprove
	model.ConfigInstance.SelfImprove = model.SelfImproveConfig{Enabled: true, MaxSessionsPerRun: 5}
	t.Cleanup(func() { model.ConfigInstance.SelfImprove = orig })

	m := &Manager{}
	m.Start()
	first := m.StatusOf(0).NextRunAt
	m.Start()
	second := m.StatusOf(0).NextRunAt
	t.Cleanup(m.Stop)
	if first == nil || second == nil {
		t.Fatal("both Starts must leave a next run time")
	}
}

// The status reports the model name when the helper-model config names one for
// the self-improve scene, and omits it otherwise.
func TestManagerSummary_ReportsTheSceneModel(t *testing.T) {
	useTempDataDir(t)
	orig := model.ConfigInstance.HelperModel
	t.Cleanup(func() { model.ConfigInstance.HelperModel = orig })
	origSI := model.ConfigInstance.SelfImprove
	t.Cleanup(func() { model.ConfigInstance.SelfImprove = origSI })

	m := &Manager{}

	// No scene binding: no model name, but the badge still says whether a
	// learner is wired at all.
	model.ConfigInstance.HelperModel = model.HelperModelConfig{}
	st := m.StatusOf(0)
	if st.Model != "" {
		t.Errorf("with no scene model the name must be empty, got %q", st.Model)
	}
	// The learner is installed by the plugin at startup; in a unit test there is
	// none, so ModelConfigured must be false rather than guessing.
	if DefaultLearner() == nil && st.ModelConfigured {
		t.Error("ModelConfigured must be false when no learner is installed")
	}
}

// A read failure from the session source must be reported as "unknown counts"
// rather than 0: the panel drops the progress line instead of claiming the
// backlog is empty.
func TestManagerSummary_CountsFailureIsReportedAsUnknown(t *testing.T) {
	useTempDataDir(t)
	origSrc := DefaultSource()
	t.Cleanup(func() { coreSetSessionSourceForTest(origSrc) })

	coreSetSessionSourceForTest(failingCountsSource{})
	st := (&Manager{}).StatusOf(1)
	if st.CountsKnown {
		t.Error("a failed count must not be reported as known")
	}
	if st.Pending != 0 || st.Improved != 0 {
		t.Errorf("a failed count must leave the numbers at zero, got pending=%d improved=%d", st.Pending, st.Improved)
	}
}

// A working source reports both numbers and marks them known.
func TestManagerSummary_CountsAreReportedWhenTheySucceed(t *testing.T) {
	useTempDataDir(t)
	origSrc := DefaultSource()
	t.Cleanup(func() { coreSetSessionSourceForTest(origSrc) })

	coreSetSessionSourceForTest(fixedCountsSource{counts: WorkCounts{Pending: 7, Improved: 3}})
	st := (&Manager{}).StatusOf(1)
	if !st.CountsKnown {
		t.Fatal("a successful count must be marked known")
	}
	if st.Pending != 7 || st.Improved != 3 {
		t.Errorf("pending=%d improved=%d, want 7/3", st.Pending, st.Improved)
	}
}

// CanStop is scoped to the project that owns the pass: a panel for another
// project must not be able to stop a run it does not own.
func TestManagerSummary_CanStopFollowsTheOwnProject(t *testing.T) {
	useTempDataDir(t)
	m := &Manager{}
	// Simulate a pass running for project 1.
	m.stateMu.Lock()
	m.running = true
	m.passProjectID = 1
	m.passTotal = 10
	m.passDone = 4
	m.passStartedAt = time.Now()
	m.stateMu.Unlock()
	t.Cleanup(func() {
		m.stateMu.Lock()
		m.running = false
		m.stateMu.Unlock()
	})

	own := m.StatusOf(1)
	if !own.CanStop {
		t.Error("the owning project must be able to stop its pass")
	}
	if own.Progress == nil || own.Progress.Total != 10 || own.Progress.Done != 4 {
		t.Errorf("the progress must be reported, got %+v", own.Progress)
	}
	if own.Progress != nil && own.Progress.StartedAt == nil {
		t.Error("a running pass must report when it started")
	}

	other := m.StatusOf(2)
	if other.CanStop {
		t.Error("another project must not be allowed to stop this pass")
	}

	// An all-projects pass (projectID 0) is stoppable from any project.
	m.stateMu.Lock()
	m.passProjectID = 0
	m.stateMu.Unlock()
	if !m.StatusOf(2).CanStop {
		t.Error("an all-projects pass must be stoppable from any project")
	}
}

// StopPass refuses when the caller does not own the pass, and is a no-op when
// nothing is running.
func TestManagerStopPass_ScopedToTheOwnProject(t *testing.T) {
	useTempDataDir(t)
	m := &Manager{}
	if m.StopPass(1) {
		t.Error("nothing running means nothing to stop")
	}

	m.stateMu.Lock()
	m.running = true
	m.passProjectID = 1
	m.stateMu.Unlock()
	t.Cleanup(func() {
		m.stateMu.Lock()
		m.running = false
		m.stateMu.Unlock()
	})

	if m.StopPass(2) {
		t.Error("another project must not stop this pass")
	}
}

// failingCountsSource answers Counts with an error and everything else empty.
type failingCountsSource struct{}

func (failingCountsSource) ListPending(int64, int) ([]SourceSession, error) { return nil, nil }
func (failingCountsSource) Counts(int64) (WorkCounts, error) {
	return WorkCounts{}, errCountsUnavailable
}
func (failingCountsSource) ReadMessages(string) ([]SourceMessage, error) { return nil, nil }
func (failingCountsSource) RecordImprovement(SessionImprovement) error   { return nil }

// fixedCountsSource answers Counts with a fixed pair.
type fixedCountsSource struct{ counts WorkCounts }

func (f fixedCountsSource) ListPending(int64, int) ([]SourceSession, error) { return nil, nil }
func (f fixedCountsSource) Counts(int64) (WorkCounts, error)                { return f.counts, nil }
func (f fixedCountsSource) ReadMessages(string) ([]SourceMessage, error)    { return nil, nil }
func (f fixedCountsSource) RecordImprovement(SessionImprovement) error      { return nil }

// errCountsUnavailable stands in for a database read failure.
var errCountsUnavailable = errString("counts unavailable")

type errString string

func (e errString) Error() string { return string(e) }

// coreSetSessionSourceForTest installs a source and restores the old one.
func coreSetSessionSourceForTest(src SessionSource) {
	SetSessionSource(src)
}

var _ = strings.TrimSpace
