package fakegithub

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	gh "github.com/google/go-github/v71/github"
)

// Defaults of the control calls.
const (
	defaultBase       = "main"
	defaultAuthor     = "mock-user"
	defaultFileStatus = "modified"
	defaultPushRef    = "refs/heads/main"
	forkOwner         = "mock-fork"
)

// controlResponse is the answer of a mutating control call: the resulting
// pull request, when the call is about one, and the webhook's outcome.
type controlResponse struct {
	PullRequest *gh.PullRequest `json:"pull_request,omitempty"`
	Webhook     delivery        `json:"webhook"`
}

// controlError is a control call refused with status and message.
type controlError struct {
	status int
	msg    string
}

// routeControl registers the control API under /_mock/; any other path 404s.
func (s *Server) routeControl(mux *http.ServeMux) {
	const pull = "/_mock/repos/{owner}/{repo}/pulls/{number}"
	mux.HandleFunc("POST /_mock/repos/{owner}/{repo}/pulls", s.openPull)
	mux.HandleFunc("POST "+pull+"/labels", s.addLabel)
	mux.HandleFunc("DELETE "+pull+"/labels/{name}", s.removeLabel)
	mux.HandleFunc("POST "+pull+"/push", s.pushPull)
	mux.HandleFunc("POST "+pull+"/close", s.closePull)
	mux.HandleFunc("POST "+pull+"/reopen", s.reopenPull)
	mux.HandleFunc("GET "+pull+"/comments", s.readComments)
	mux.HandleFunc("POST "+pull+"/comments", s.commentPull)
	mux.HandleFunc("POST /_mock/repos/{owner}/{repo}/push", s.pushRepo)
	mux.HandleFunc("PUT /_mock/repos/{owner}/{repo}/collaborators/{login}/permission", s.setPermission)
	mux.HandleFunc("GET /_mock/stats", s.stats)
	mux.HandleFunc("POST /_mock/reset", s.reset)
	mux.HandleFunc("/_mock/", func(w http.ResponseWriter, _ *http.Request) { notFound(w) })
}

// openRequest is the body of the open call.
type openRequest struct {
	Number  *int          `json:"number"`
	HeadRef string        `json:"head_ref"`
	HeadSHA string        `json:"head_sha"`
	Base    string        `json:"base"`
	Author  string        `json:"author"`
	Labels  []string      `json:"labels"`
	Fork    bool          `json:"fork"`
	Files   []changedFile `json:"files"`
}

// openPull opens a pull request and sends pull_request opened.
func (s *Server) openPull(w http.ResponseWriter, r *http.Request) {
	var in openRequest
	if err := decode(r, &in, false); err != nil {
		writeMessage(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.HeadRef == "" || in.HeadSHA == "" {
		writeMessage(w, http.StatusBadRequest, "head_ref and head_sha are required")
		return
	}
	files, cerr := normalizeFiles(in.Files)
	if cerr != nil {
		writeMessage(w, cerr.status, cerr.msg)
		return
	}
	owner, name := r.PathValue("owner"), r.PathValue("repo")
	s.mu.Lock()
	repo := s.repo(owner, name)
	number, cerr := nextNumber(repo, in.Number)
	if cerr != nil {
		s.mu.Unlock()
		writeMessage(w, cerr.status, cerr.msg)
		return
	}
	now := time.Now()
	pr := &pullRequest{
		id:       s.newID(),
		number:   number,
		open:     true,
		headRef:  in.HeadRef,
		headSHA:  in.HeadSHA,
		headRepo: repo.owner + "/" + repo.name,
		baseRef:  cmp.Or(in.Base, defaultBase),
		author:   cmp.Or(in.Author, defaultAuthor),
		labels:   slices.Clone(in.Labels),
		files:    files,
		created:  now,
		updated:  now,
	}
	for _, l := range pr.labels {
		pr.labeled = append(pr.labeled, labeledEvent{actor: pr.author, label: l})
	}
	if in.Fork {
		pr.headRepo = forkOwner + "/" + repo.name
	}
	repo.pulls[number] = pr
	out, ev := s.pullJSON(repo, pr), s.pullEvent(repo, pr, "opened", "")
	s.mu.Unlock()
	writeJSON(
		w,
		http.StatusCreated,
		controlResponse{PullRequest: out, Webhook: s.send(r.Context(), "pull_request", "opened", ev)},
	)
}

// nextNumber returns the number of a new pull request of repo: want, which
// must be positive and free, or the next free number. s.mu must be held.
func nextNumber(repo *repository, want *int) (int, *controlError) {
	if want != nil {
		if *want < 1 {
			return 0, &controlError{http.StatusBadRequest, "number must be positive"}
		}
		if repo.pulls[*want] != nil {
			return 0, &controlError{http.StatusConflict, "pull request " + strconv.Itoa(*want) + " exists"}
		}
		return *want, nil
	}
	n := 1
	for existing := range repo.pulls {
		n = max(n, existing+1)
	}
	return n, nil
}

// normalizeFiles checks that every file has a filename and defaults its
// status. nil stays nil.
func normalizeFiles(files []changedFile) ([]changedFile, *controlError) {
	if files == nil {
		return nil, nil
	}
	out := make([]changedFile, len(files))
	for i, f := range files {
		if f.Filename == "" {
			return nil, &controlError{http.StatusBadRequest, "every file needs a filename"}
		}
		f.Status = cmp.Or(f.Status, defaultFileStatus)
		out[i] = f
	}
	return out, nil
}

// labelRequest is the body of the label call. Sender is who adds the label,
// the pull request's author when empty.
type labelRequest struct {
	Name   string `json:"name"`
	Sender string `json:"sender"`
}

// addLabel adds a label, records its labeled event by the sender, and sends
// pull_request labeled. A label the pull request has is not added twice nor
// recorded again, as on GitHub, and the webhook is still sent.
func (s *Server) addLabel(w http.ResponseWriter, r *http.Request) {
	var in labelRequest
	if err := decode(r, &in, false); err != nil || in.Name == "" {
		writeMessage(w, http.StatusBadRequest, "name is required")
		return
	}
	s.change(w, r, "labeled", in.Name, func(pr *pullRequest) *controlError {
		if !slices.Contains(pr.labels, in.Name) {
			pr.labels = append(pr.labels, in.Name)
			pr.labeled = append(pr.labeled, labeledEvent{actor: cmp.Or(in.Sender, pr.author), label: in.Name})
		}
		return nil
	})
}

// removeLabel removes a label and sends pull_request unlabeled; a label the
// pull request does not have 404s.
func (s *Server) removeLabel(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	s.change(w, r, "unlabeled", name, func(pr *pullRequest) *controlError {
		i := slices.Index(pr.labels, name)
		if i < 0 {
			return &controlError{http.StatusNotFound, "Label does not exist"}
		}
		pr.labels = slices.Delete(pr.labels, i, i+1)
		return nil
	})
}

// pushRequest is the body of the pull request push call.
type pushRequest struct {
	HeadSHA string        `json:"head_sha"`
	Files   []changedFile `json:"files"`
}

// pushPull sets a new head SHA, and the files when given, and sends
// pull_request synchronize.
func (s *Server) pushPull(w http.ResponseWriter, r *http.Request) {
	var in pushRequest
	if err := decode(r, &in, false); err != nil || in.HeadSHA == "" {
		writeMessage(w, http.StatusBadRequest, "head_sha is required")
		return
	}
	files, cerr := normalizeFiles(in.Files)
	if cerr != nil {
		writeMessage(w, cerr.status, cerr.msg)
		return
	}
	s.change(w, r, "synchronize", "", func(pr *pullRequest) *controlError {
		pr.headSHA = in.HeadSHA
		if files != nil {
			pr.files = files
		}
		return nil
	})
}

// closeRequest is the body of the close call.
type closeRequest struct {
	Merged bool `json:"merged"`
}

// closePull closes the pull request, merged or not, and sends pull_request
// closed.
func (s *Server) closePull(w http.ResponseWriter, r *http.Request) {
	var in closeRequest
	if err := decode(r, &in, true); err != nil {
		writeMessage(w, http.StatusBadRequest, err.Error())
		return
	}
	s.change(w, r, "closed", "", func(pr *pullRequest) *controlError {
		pr.open, pr.merged = false, in.Merged
		return nil
	})
}

// reopenPull reopens the pull request and sends pull_request reopened.
func (s *Server) reopenPull(w http.ResponseWriter, r *http.Request) {
	s.change(w, r, "reopened", "", func(pr *pullRequest) *controlError {
		pr.open, pr.merged = true, false
		return nil
	})
}

// commentRequest is the body of the comment call: who comments, and the
// comment's text.
type commentRequest struct {
	User string `json:"user"`
	Body string `json:"body"`
}

// commentPull sends issue_comment created for a comment by user on the pull
// request. The comment is not stored and the pull request is not changed.
// An unknown pull request 404s.
func (s *Server) commentPull(w http.ResponseWriter, r *http.Request) {
	var in commentRequest
	if err := decode(r, &in, false); err != nil || in.User == "" || in.Body == "" {
		writeMessage(w, http.StatusBadRequest, "user and body are required")
		return
	}
	number, err := strconv.Atoi(r.PathValue("number"))
	if err != nil {
		notFound(w)
		return
	}
	s.mu.Lock()
	repo, pr := s.pull(r.PathValue("owner"), r.PathValue("repo"), number)
	if pr == nil {
		s.mu.Unlock()
		notFound(w)
		return
	}
	out := s.pullJSON(repo, pr)
	ev := &gh.IssueCommentEvent{
		Action: gh.Ptr("created"),
		Issue: &gh.Issue{
			Number:           out.Number,
			State:            out.State,
			HTMLURL:          out.HTMLURL,
			User:             out.User,
			PullRequestLinks: &gh.PullRequestLinks{HTMLURL: out.HTMLURL},
		},
		Comment:      &gh.IssueComment{Body: gh.Ptr(in.Body), User: &gh.User{Login: gh.Ptr(in.User)}},
		Repo:         s.repoJSON(repo.owner, repo.name),
		Sender:       &gh.User{Login: gh.Ptr(in.User)},
		Installation: &gh.Installation{ID: gh.Ptr(s.cfg.InstallationID)},
	}
	s.mu.Unlock()
	writeJSON(
		w,
		http.StatusOK,
		controlResponse{PullRequest: out, Webhook: s.send(r.Context(), "issue_comment", "created", ev)},
	)
}

// change applies fn to the request's pull request under s.mu, then sends
// pull_request action (with label on labeled and unlabeled) and answers with
// the pull request and the webhook's outcome. An unknown pull request 404s.
func (s *Server) change(
	w http.ResponseWriter,
	r *http.Request,
	action, label string,
	fn func(*pullRequest) *controlError,
) {
	number, err := strconv.Atoi(r.PathValue("number"))
	if err != nil {
		notFound(w)
		return
	}
	s.mu.Lock()
	repo, pr := s.pull(r.PathValue("owner"), r.PathValue("repo"), number)
	if pr == nil {
		s.mu.Unlock()
		notFound(w)
		return
	}
	if cerr := fn(pr); cerr != nil {
		s.mu.Unlock()
		writeMessage(w, cerr.status, cerr.msg)
		return
	}
	pr.updated = time.Now()
	out, ev := s.pullJSON(repo, pr), s.pullEvent(repo, pr, action, label)
	s.mu.Unlock()
	writeJSON(
		w,
		http.StatusOK,
		controlResponse{PullRequest: out, Webhook: s.send(r.Context(), "pull_request", action, ev)},
	)
}

// pullEvent is the pull_request webhook of action on pr, with label when
// set. s.mu must be held.
func (s *Server) pullEvent(repo *repository, pr *pullRequest, action, label string) *gh.PullRequestEvent {
	ev := &gh.PullRequestEvent{
		Action:       gh.Ptr(action),
		Number:       gh.Ptr(pr.number),
		PullRequest:  s.pullJSON(repo, pr),
		Repo:         s.repoJSON(repo.owner, repo.name),
		Sender:       &gh.User{Login: gh.Ptr(pr.author)},
		Installation: &gh.Installation{ID: gh.Ptr(s.cfg.InstallationID)},
	}
	if label != "" {
		ev.Label = &gh.Label{Name: gh.Ptr(label)}
	}
	return ev
}

// repoPushRequest is the body of the repository push call.
type repoPushRequest struct {
	Ref     string `json:"ref"`
	After   string `json:"after"`
	Deleted bool   `json:"deleted"`
}

// pushRepo sends a push webhook of the repository.
func (s *Server) pushRepo(w http.ResponseWriter, r *http.Request) {
	var in repoPushRequest
	if err := decode(r, &in, false); err != nil || in.After == "" {
		writeMessage(w, http.StatusBadRequest, "after is required")
		return
	}
	s.mu.Lock()
	repo := s.repo(r.PathValue("owner"), r.PathValue("repo"))
	full := s.repoJSON(repo.owner, repo.name)
	s.mu.Unlock()
	ev := &gh.PushEvent{
		Ref:     gh.Ptr(cmp.Or(in.Ref, defaultPushRef)),
		After:   gh.Ptr(in.After),
		Deleted: gh.Ptr(in.Deleted),
		Repo: &gh.PushEventRepository{
			Name:          full.Name,
			FullName:      full.FullName,
			Owner:         full.Owner,
			HTMLURL:       full.HTMLURL,
			CloneURL:      full.CloneURL,
			DefaultBranch: full.DefaultBranch,
		},
		Sender:       &gh.User{Login: gh.Ptr(defaultAuthor)},
		Installation: &gh.Installation{ID: gh.Ptr(s.cfg.InstallationID)},
	}
	writeJSON(w, http.StatusOK, controlResponse{Webhook: s.send(r.Context(), "push", "", ev)})
}

// Collaborator roles, from the least to the most access.
const (
	roleNone     = "none"
	roleRead     = "read"
	roleTriage   = "triage"
	roleWrite    = "write"
	roleMaintain = "maintain"
	roleAdmin    = "admin"
)

// defaultRole is the collaborator role of a login no permission call set.
const defaultRole = roleWrite

// permissionUnknown is the permission call's value for a login the mock
// does not know: its permission read answers 404. It is not a role.
const permissionUnknown = "unknown"

// roles are the collaborator roles, from the least to the most access.
var roles = []string{ //nolint:gochecknoglobals // fixed table
	roleNone,
	roleRead,
	roleTriage,
	roleWrite,
	roleMaintain,
	roleAdmin,
}

// grants are the permissions of the permission read and the least role that
// grants each.
var grants = map[string]string{ //nolint:gochecknoglobals // fixed table
	"pull": roleRead, roleTriage: roleTriage, "push": roleWrite, roleMaintain: roleMaintain, roleAdmin: roleAdmin,
}

// permissionJSON is the permission of login with role, as GET
// /repos/{owner}/{repo}/collaborators/{username}/permission returns it:
// permission folds maintain into write and triage into read, role_name is
// "" for none, and user.permissions holds what role grants.
func permissionJSON(login, role string) *gh.RepositoryPermissionLevel {
	rank := slices.Index(roles, role)
	perms := map[string]bool{}
	for perm, least := range grants {
		perms[perm] = rank >= slices.Index(roles, least)
	}
	permission, name := role, role
	switch role {
	case roleMaintain:
		permission = roleWrite
	case roleTriage:
		permission = roleRead
	case roleNone:
		name = ""
	}
	return &gh.RepositoryPermissionLevel{
		Permission: gh.Ptr(permission),
		RoleName:   gh.Ptr(name),
		User:       &gh.User{Login: gh.Ptr(login), Permissions: perms, RoleName: gh.Ptr(name)},
	}
}

// permissionRequest is the body of the permission call.
type permissionRequest struct {
	Permission string `json:"permission"`
}

// setPermission sets the role of a login on the repository: admin, maintain,
// write, triage, read or none, or makes it a login the mock does not know
// (unknown). It sends no webhook.
func (s *Server) setPermission(w http.ResponseWriter, r *http.Request) {
	var in permissionRequest
	if err := decode(r, &in, false); err != nil {
		writeMessage(w, http.StatusBadRequest, err.Error())
		return
	}
	if !slices.Contains(roles, in.Permission) && in.Permission != permissionUnknown {
		writeMessage(w, http.StatusBadRequest,
			"permission must be admin, maintain, write, triage, read, none or unknown")
		return
	}
	login := r.PathValue("login")
	s.mu.Lock()
	s.repo(r.PathValue("owner"), r.PathValue("repo")).roles[strings.ToLower(login)] = in.Permission
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, permissionJSON(login, in.Permission))
}

// readComments answers the comments of the pull request, in order.
func (s *Server) readComments(w http.ResponseWriter, r *http.Request) {
	s.withPull(w, r, func(_ *repository, pr *pullRequest) {
		writeJSON(w, http.StatusOK, s.commentsJSON(pr))
	})
}

// stats answers the API calls per route since the start or the last reset.
func (s *Server) stats(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	calls := maps.Clone(s.calls)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, calls)
}

// reset clears the repositories, pull requests, comments, labeled events,
// collaborator roles and API call counters.
func (s *Server) reset(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	s.resetLocked()
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// decode reads the request's JSON body into v, refusing unknown fields. An
// empty body is accepted when optional.
func decode(r *http.Request, v any, optional bool) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if optional && errors.Is(err, io.EOF) {
		return nil
	}
	return err
}
