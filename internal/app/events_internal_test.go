package app

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/badilhq/badil/internal/catalog"
	"github.com/badilhq/badil/internal/forge"
	"github.com/badilhq/badil/internal/forge/github/githubtest"
	"github.com/badilhq/badil/internal/lifecycle"
	"github.com/badilhq/badil/internal/metrics"
)

// commandFake is the store and forge of an App running PR comment commands.
// Its catalog holds front, on acme/front. CanWrite answers canWrite or
// writeErr; GetPullRequest fails. Both record their calls. Methods it does
// not define panic.
type commandFake struct {
	Store
	forge.Forge
	githubtest.URLs

	canWrite bool
	writeErr error

	mu        sync.Mutex
	writeArgs []string
	prReads   []string
}

func (f *commandFake) FetchServiceCatalog(context.Context) (*catalog.Catalog, error) {
	return catalog.Parse([]byte("services:\n  front: {repo: https://github.com/acme/front.git}\n"))
}

func (f *commandFake) CanWrite(_ context.Context, owner, repo, login string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writeArgs = append(f.writeArgs, owner+"/"+repo+" "+login)
	return f.canWrite, f.writeErr
}

func (f *commandFake) GetPullRequest(_ context.Context, owner, repo string, number int) (*forge.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prReads = append(f.prReads, owner+"/"+repo+"#"+strconv.Itoa(number))
	return nil, forge.ErrNotFound
}

func (f *commandFake) ParseRepoURL(u string) (string, string, bool) { return f.URLs.ParseRepoURL(u) }

func (f *commandFake) ParsePRURL(u string) (string, string, int, bool) { return f.URLs.ParsePRURL(u) }

func (f *commandFake) calls() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.writeArgs, f.prReads
}

// redeployComment is a /preview redeploy comment by octocat on the open PR
// acme/front#7.
func redeployComment() forge.CommentEvent {
	return forge.CommentEvent{
		Owner: "acme", Repo: "front", FullName: "acme/front", Number: 7,
		Action: "created", Body: "/preview redeploy", Commenter: "octocat",
		PullRequest: true, Open: true,
	}
}

// runComment runs OnComment of e on an App over f and waits for its jobs. It
// returns the logs and the metrics.
func runComment(t *testing.T, f *commandFake, e forge.CommentEvent) (string, *metrics.Metrics, *App) {
	t.Helper()
	logs := captureText(t)
	m := metrics.New()
	a := New(Config{Store: f, Forge: f, Metrics: m})
	a.OnComment(context.Background(), e)
	if err := a.WaitBackground(context.Background()); err != nil {
		t.Fatalf("WaitBackground: %v", err)
	}
	return logs.String(), m, a
}

// assertPRCommands fails t unless m's badil_pr_commands_total series are
// exactly series ("" for none).
func assertPRCommands(t *testing.T, m *metrics.Metrics, series string) {
	t.Helper()
	expected := ""
	if series != "" {
		expected = "# HELP badil_pr_commands_total Pull request comment commands, by command and result.\n" +
			"# TYPE badil_pr_commands_total counter\n" + series
	}
	err := testutil.GatherAndCompare(m.Gatherer(), strings.NewReader(expected), "badil_pr_commands_total")
	if err != nil {
		t.Error(err)
	}
}

func TestOnComment_IgnoresOtherComments(t *testing.T) {
	for name, edit := range map[string]func(*forge.CommentEvent){
		"edited":       func(e *forge.CommentEvent) { e.Action = "edited" },
		"issue":        func(e *forge.CommentEvent) { e.PullRequest = false },
		"other text":   func(e *forge.CommentEvent) { e.Body = "please /preview redeploy" },
		"case differs": func(e *forge.CommentEvent) { e.Body = "/Preview redeploy" },
		"extra word":   func(e *forge.CommentEvent) { e.Body = "/preview redeploy now" },
	} {
		t.Run(name, func(t *testing.T) {
			e := redeployComment()
			edit(&e)
			f := &commandFake{canWrite: true}
			logs, m, _ := runComment(t, f, e)

			if logs != "" {
				t.Errorf("logs = %q, want none", logs)
			}
			assertPRCommands(t, m, "")
			if writes, reads := f.calls(); len(writes)+len(reads) != 0 {
				t.Errorf("forge calls = %v %v, want none", writes, reads)
			}
		})
	}
}

func TestOnComment_ClosedPR(t *testing.T) {
	e := redeployComment()
	e.Open = false
	f := &commandFake{canWrite: true}
	logs, m, _ := runComment(t, f, e)

	want := `level=INFO msg="pr command" repo=acme/front pr_number=7 command=redeploy commenter=octocat ` +
		`result=ignored reason="closed pr"` + "\n"
	if logs != want {
		t.Errorf("logs = %q, want %q", logs, want)
	}
	assertPRCommands(t, m, `badil_pr_commands_total{command="redeploy",result="ignored"} 1`+"\n")
	if writes, reads := f.calls(); len(writes)+len(reads) != 0 {
		t.Errorf("forge calls = %v %v, want none", writes, reads)
	}
}

func TestOnComment_Refused(t *testing.T) {
	f := &commandFake{canWrite: false}
	logs, m, _ := runComment(t, f, redeployComment())

	want := `level=INFO msg="pr command" repo=acme/front pr_number=7 command=redeploy commenter=octocat ` +
		`result=refused reason="commenter without write access"` + "\n"
	if logs != want {
		t.Errorf("logs = %q, want %q", logs, want)
	}
	assertPRCommands(t, m, `badil_pr_commands_total{command="redeploy",result="refused"} 1`+"\n")
	writes, reads := f.calls()
	if !reflect.DeepEqual(writes, []string{"acme/front octocat"}) || len(reads) != 0 {
		t.Errorf("forge calls = %v %v, want the write check only", writes, reads)
	}
}

func TestOnComment_PermissionReadFails(t *testing.T) {
	f := &commandFake{writeErr: errors.New("boom")}
	logs, m, _ := runComment(t, f, redeployComment())

	want := `level=ERROR msg="pr command" repo=acme/front pr_number=7 command=redeploy commenter=octocat ` +
		`result=failed error=boom` + "\n"
	if logs != want {
		t.Errorf("logs = %q, want %q", logs, want)
	}
	assertPRCommands(t, m, `badil_pr_commands_total{command="redeploy",result="failed"} 1`+"\n")
	if _, reads := f.calls(); len(reads) != 0 {
		t.Errorf("PR reads = %v, want none", reads)
	}
}

func TestOnComment_QueuesForcedReconcile(t *testing.T) {
	e := redeployComment()
	e.Body = "  /preview redeploy\n"
	f := &commandFake{canWrite: true}
	logs, m, a := runComment(t, f, e)

	want := `level=INFO msg="pr command" repo=acme/front pr_number=7 command=redeploy commenter=octocat ` +
		`result=queued` + "\n"
	if !strings.HasPrefix(logs, want) {
		t.Errorf("logs = %q, want them to start with %q", logs, want)
	}
	assertPRCommands(t, m, `badil_pr_commands_total{command="redeploy",result="queued"} 1`+"\n")
	if _, reads := f.calls(); !reflect.DeepEqual(reads, []string{"acme/front#7"}) {
		t.Errorf("PR reads = %v, want the queued reconcile's read of acme/front#7", reads)
	}
	target := lifecycle.Target{Owner: "acme", Repo: "front", FullName: "acme/front", Number: 7}
	if out, ok := a.LatestOutcome(target); !ok || out.Outcome != lifecycle.OutcomeFailed {
		t.Errorf("latest outcome = %+v, %v, want the queued reconcile's failed outcome", out, ok)
	}
}

func TestRedeployEvent_Forced(t *testing.T) {
	got := redeployEvent(redeployComment())
	want := lifecycle.Event{
		Target: lifecycle.Target{Owner: "acme", Repo: "front", FullName: "acme/front", Number: 7},
		Action: "redeploy",
		Force:  true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("redeployEvent = %+v, want %+v", got, want)
	}
}
