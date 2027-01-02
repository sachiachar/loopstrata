package substrate

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	ateapi "go.ate.dev/substrate/api/ateapi/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/testcluster"
	"loopstrata.org/controller/testlog"
)

// --- the stand-in's sandboxes, as Substrate's code does them ---

func at(r *ateapi.ObjectRef) string { return r.GetAtespace() + "/" + r.GetName() }

func (s *standIn) did(what, name string) { s.log = append(s.log, what+" "+name) }

// answer is what a call that changed something gives, or an error if its answer is lost.
func (s *standIn) answer() error {
	if s.lose {
		return status.Error(codes.Unavailable, "secret words")
	}
	return nil
}

func (s *standIn) GetActorTemplate(ctx context.Context, r *ateapi.GetActorTemplateRequest) (*ateapi.ActorTemplate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.begin(ctx, "get template", at(r.ActorTemplate)); err != nil {
		return nil, err
	}
	if t := s.templates[at(r.ActorTemplate)]; t != nil {
		return proto.CloneOf(t), nil
	}
	return nil, status.Error(codes.NotFound, "secret words")
}

func (s *standIn) CreateActorTemplate(ctx context.Context, r *ateapi.CreateActorTemplateRequest) (*ateapi.ActorTemplate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := r.ActorTemplate.Metadata.Atespace + "/" + r.ActorTemplate.Metadata.Name
	if err := s.begin(ctx, "make template", name); err != nil {
		return nil, err
	}
	if s.templates[name] != nil {
		return nil, status.Error(codes.AlreadyExists, "secret words")
	}
	t := proto.CloneOf(r.ActorTemplate)
	t.Metadata.Uid, t.Metadata.Version, t.Status = "u", 1, &ateapi.ActorTemplateStatus{}
	s.templates[name] = t
	s.did("make template", name)
	return t, s.answer()
}

func (s *standIn) DeleteActorTemplate(ctx context.Context, r *ateapi.DeleteActorTemplateRequest) (*ateapi.ActorTemplate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.templates[at(r.ActorTemplate)]
	if t == nil {
		return nil, status.Error(codes.NotFound, "secret words")
	}
	delete(s.templates, at(r.ActorTemplate))
	s.did("delete template", at(r.ActorTemplate))
	return t, s.answer()
}

// page gives one name a page, and an empty page first.
func page(names []string, token string) (one []string, next string) {
	slices.Sort(names)
	n := 0
	if token == "" {
		return nil, "0"
	}
	_, _ = fmt.Sscan(token, &n)
	if n >= len(names) {
		return nil, ""
	}
	if n+1 < len(names) {
		next = fmt.Sprint(n + 1)
	}
	return names[n : n+1], next
}

func within[V any](of map[string]V, space string) (names []string) {
	for name := range of {
		if strings.HasPrefix(name, space+"/") {
			names = append(names, name)
		}
	}
	return names
}

func (s *standIn) ListActorTemplates(ctx context.Context, r *ateapi.ListActorTemplatesRequest) (*ateapi.ListActorTemplatesResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	names, next := page(within(s.templates, r.Atespace), r.Options.PageToken)
	out := &ateapi.ListActorTemplatesResponse{NextPageToken: next}
	for _, n := range names {
		out.ActorTemplates = append(out.ActorTemplates, proto.CloneOf(s.templates[n]))
	}
	return out, s.begin(ctx, "list templates", r.Atespace)
}

func (s *standIn) ListActors(ctx context.Context, r *ateapi.ListActorsRequest) (*ateapi.ListActorsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	names, next := page(within(s.actors, r.Atespace), r.Options.PageToken)
	out := &ateapi.ListActorsResponse{NextPageToken: next}
	for _, n := range names {
		out.Actors = append(out.Actors, proto.CloneOf(s.actors[n]))
	}
	return out, s.begin(ctx, "list actors", r.Atespace)
}

func (s *standIn) GetActor(ctx context.Context, r *ateapi.GetActorRequest) (*ateapi.Actor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.begin(ctx, "get actor", at(r.Actor)); err != nil {
		return nil, err
	}
	if a := s.actors[at(r.Actor)]; a != nil {
		return proto.CloneOf(a), nil
	}
	return nil, status.Error(codes.NotFound, "secret words")
}

func (s *standIn) CreateActor(ctx context.Context, r *ateapi.CreateActorRequest) (*ateapi.Actor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := r.Actor.Metadata.Atespace + "/" + r.Actor.Metadata.Name
	if err := s.begin(ctx, "make actor", name); err != nil {
		return nil, err
	}
	if s.actors[name] != nil {
		return nil, status.Error(codes.AlreadyExists, "secret words")
	}
	a := proto.CloneOf(r.Actor)
	a.Status = &ateapi.ActorStatus{State: ateapi.ActorState_ACTOR_STATE_SUSPENDED}
	s.actors[name] = a
	s.did("make actor", name)
	return proto.CloneOf(a), s.answer()
}

func (s *standIn) state(name string, is ateapi.ActorState) {
	if a := s.actors[name]; a != nil {
		a.Status = &ateapi.ActorStatus{State: is}
	}
}

func (s *standIn) ResumeActor(ctx context.Context, r *ateapi.ResumeActorRequest) (*ateapi.ResumeActorResponse, error) {
	name := at(r.Actor)
	s.mu.Lock()
	if err := s.begin(ctx, "resume", name); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if s.actors[name] == nil {
		s.mu.Unlock()
		return nil, status.Error(codes.NotFound, "secret words")
	}
	s.did("resume", name)
	s.state(name, ateapi.ActorState_ACTOR_STATE_RESUMING)
	s.mu.Unlock()
	select {
	case <-ctx.Done(): // the worker stops the start, and the actor stays as it is
		s.set(func() { s.did("left", name) })
		return nil, status.FromContextError(ctx.Err()).Err()
	case err := <-s.answers:
		s.mu.Lock()
		defer s.mu.Unlock()
		switch status.Code(err) {
		case codes.OK:
			s.state(name, ateapi.ActorState_ACTOR_STATE_RUNNING)
		case codes.ResourceExhausted, codes.FailedPrecondition:
			s.state(name, ateapi.ActorState_ACTOR_STATE_SUSPENDED)
			if s.crashes {
				s.state(name, ateapi.ActorState_ACTOR_STATE_CRASHED)
			}
		case codes.Internal:
			s.state(name, ateapi.ActorState_ACTOR_STATE_CRASHED)
		}
		return &ateapi.ResumeActorResponse{}, err
	}
}

func (s *standIn) SuspendActor(ctx context.Context, r *ateapi.SuspendActorRequest) (*ateapi.SuspendActorResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := at(r.Actor)
	if err := s.begin(ctx, "suspend", name); err != nil {
		return nil, err
	}
	switch {
	case s.actors[name] == nil:
		return nil, status.Error(codes.NotFound, "secret words")
	case r.Options.GetMode() != ateapi.DurabilityMode_DURABILITY_MODE_SYNCHRONOUS:
		return nil, status.Error(codes.InvalidArgument, "secret words")
	}
	s.state(name, ateapi.ActorState_ACTOR_STATE_SUSPENDED)
	s.did("suspend", name)
	return &ateapi.SuspendActorResponse{}, s.answer()
}

func (s *standIn) DeleteActor(ctx context.Context, r *ateapi.DeleteActorRequest) (*ateapi.Actor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.begin(ctx, "delete actor", at(r.Actor)); err != nil {
		return nil, err
	}
	a := s.actors[at(r.Actor)]
	if a == nil {
		return nil, status.Error(codes.NotFound, "secret words")
	}
	delete(s.actors, at(r.Actor))
	delete(s.policies, at(r.Actor))
	s.did("delete actor", at(r.Actor))
	return a, s.answer()
}

func (s *standIn) GetActorEgressPolicy(ctx context.Context, r *ateapi.GetActorEgressPolicyRequest) (*ateapi.EgressPolicy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.policies[at(r.Actor)]; p != nil && r.Name == "default" {
		return proto.CloneOf(p), nil
	}
	return nil, status.Error(codes.NotFound, "secret words")
}

func (s *standIn) CreateActorEgressPolicy(ctx context.Context, r *ateapi.CreateActorEgressPolicyRequest) (*ateapi.EgressPolicy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := at(r.Actor)
	if err := s.begin(ctx, "make policy", name); err != nil {
		return nil, err
	}
	switch {
	case s.actors[name] == nil:
		return nil, status.Error(codes.NotFound, "secret words")
	case s.policies[name] != nil:
		return nil, status.Error(codes.AlreadyExists, "secret words")
	case r.EgressPolicy.Metadata.Name != "default" || r.EgressPolicy.Metadata.Atespace != r.Actor.Atespace:
		return nil, status.Error(codes.InvalidArgument, "secret words")
	}
	p := proto.CloneOf(r.EgressPolicy)
	p.Metadata.Uid, p.Metadata.Version = "u", 1
	s.policies[name] = p
	s.did("make policy", name)
	return p, s.answer()
}

func (s *standIn) UpdateActorEgressPolicy(ctx context.Context, r *ateapi.UpdateActorEgressPolicyRequest) (*ateapi.EgressPolicy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := at(r.Actor)
	if err := s.begin(ctx, "change policy", name); err != nil {
		return nil, err
	}
	old := s.policies[name]
	switch {
	case old == nil:
		return nil, status.Error(codes.NotFound, "secret words")
	case r.EgressPolicy.Metadata.Uid != old.Metadata.Uid || r.EgressPolicy.Metadata.Version != old.Metadata.Version:
		return nil, status.Error(codes.Aborted, "secret words")
	}
	p := proto.CloneOf(r.EgressPolicy)
	p.Metadata.Version++
	s.policies[name] = p
	s.did("change policy", name)
	return p, s.answer()
}

// --- the tests ---

var (
	nobody   = drivers.Provider{}
	template = drivers.Template{Name: "helper--v1-abc123", Image: "registry.example.net/helper@sha256:" + strings.Repeat("a", 64), Port: 8080, Ready: "/readyz",
		Env: map[string]string{"AGENT_SETTINGS": "{}", "MODEL_URL": "https://broker.example.net/model"}, CPU: 500, Memory: 1 << 30, Within: 2 * time.Minute}
	broker = drivers.Reach{Hosts: []string{"broker.example.net"}, Add: []drivers.Added{{Header: "Authorization", Prefix: "Bearer ", Proof: "loopstrata-broker"}}}
	begins = drivers.Start{Name: "helper--v1-abc123", Template: "helper--v1-abc123", Only: []drivers.Reach{broker}, Within: 30 * time.Second}
)

const helper = "acme-1/helper--v1-abc123"

func (s *standIn) logged() string { s.mu.Lock(); defer s.mu.Unlock(); return strings.Join(s.log, ", ") }

// answered calls Start until it gives something else than "not yet".
func answered(t *testing.T, d *Driver, s drivers.Start) (bool, error) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if up, err := d.Start(t.Context(), nobody, "acme-1", s); up || err != nil {
			return up, err
		}
	}
	t.Fatal("it never says how the start ended")
	return false, nil
}

// A template has the image, size, port, settings and certificates of its version. It's never changed, so another one under its name is
// refused. So is a setting that the driver needs for itself.
func TestATemplate(t *testing.T) {
	s, d, _, _, _ := begin(t, serverName)
	for range 2 {
		if err := d.KeepTemplate(t.Context(), nobody, "acme-1", template); err != nil {
			t.Fatal(err)
		}
	}
	is1 := s.templates[helper]
	c := is1.GetContainers()[0]
	env := map[string]string{}
	for _, e := range c.Env {
		env[e.Name] = e.Value
	}
	if s.logged() != "make template "+helper || c.Image != template.Image || c.WakeupProbe.HttpGet.Port != 8080 || c.WakeupProbe.HttpGet.Path != "/readyz" || c.WakeupProbe.TimeoutSeconds != 120 ||
		is1.Resources.Limits.CpuMillicores != 500 || is1.Resources.Limits.MemoryBytes != 1<<30 || env["AGENT_SETTINGS"] != "{}" ||
		is1.SnapshotConfig.GoldenSnapshotConfig.Mode != ateapi.GoldenSnapshotMode_GOLDEN_SNAPSHOT_MODE_DISABLED {
		t.Error(s.logged(), is1)
	}
	for _, name := range certificates { // where the volume really is
		if env[name] != c.VolumeMounts[0].MountPath+"/"+is1.Volumes[0].SystemInfo.DataSources[0].TrustBundle.Path {
			t.Error(name, env[name])
		}
	}

	// Another version of this driver added something else: it's the same template all the same.
	s.set(func() {
		c.Env = slices.DeleteFunc(c.Env, func(e *ateapi.EnvVar) bool { return e.Name == "NODE_EXTRA_CA_CERTS" })
		slices.Reverse(c.Env)
	})
	if err := d.KeepTemplate(t.Context(), nobody, "acme-1", template); err != nil {
		t.Error(err)
	}
	for what, change := range map[string]func(*drivers.Template){
		"image": func(x *drivers.Template) { x.Image += "b" }, "port": func(x *drivers.Template) { x.Port++ }, "memory": func(x *drivers.Template) { x.Memory++ },
		"cpu": func(x *drivers.Template) { x.CPU++ }, "variable": func(x *drivers.Template) { x.Env = map[string]string{"AGENT_SETTINGS": "{}"} },
	} {
		t.Run("another "+what, func(t *testing.T) {
			other := template
			change(&other)
			is(t, d.KeepTemplate(t.Context(), nobody, "acme-1", other), "Refused", false)
		})
	}
	own := template
	own.Name, own.Env = "other", map[string]string{"SSL_CERT_FILE": "/mine"}
	is(t, d.KeepTemplate(t.Context(), nobody, "acme-1", own), "Refused", false)

	for range 2 {
		if err := d.RemoveTemplate(t.Context(), nobody, "acme-1", template.Name); err != nil {
			t.Error(err)
		}
	}
	if len(s.templates) != 0 {
		t.Error("it's still there")
	}
}

// The lists have every page, only the Org's own space, and the right state of each sandbox. If a page fails, there's an error and never
// a part of the list.
func TestTheListsHaveEveryPage(t *testing.T) {
	s, d, _, _, _ := begin(t, serverName)
	states := []ateapi.ActorState{ateapi.ActorState_ACTOR_STATE_SUSPENDED, ateapi.ActorState_ACTOR_STATE_RESUMING, ateapi.ActorState_ACTOR_STATE_RUNNING, ateapi.ActorState_ACTOR_STATE_CRASHED,
		ateapi.ActorState_ACTOR_STATE_DELETING}
	want := []drivers.SandboxState{drivers.Stopped, drivers.Starting, drivers.Running, drivers.Crashed, drivers.Leaving}
	s.set(func() {
		for n, is := range states {
			name := fmt.Sprintf("a%d", n)
			s.templates["acme-1/"+name] = &ateapi.ActorTemplate{Metadata: &ateapi.ResourceMetadata{Atespace: "acme-1", Name: name}}
			s.actors["acme-1/"+name] = &ateapi.Actor{Metadata: &ateapi.ResourceMetadata{Atespace: "acme-1", Name: name}, ActorTemplate: ref("acme-1", "t"), Status: &ateapi.ActorStatus{State: is}}
		}
		s.templates["other-2/x"], s.actors["other-2/x"] = &ateapi.ActorTemplate{}, &ateapi.Actor{}
	})
	names, err := d.Templates(t.Context(), nobody, "acme-1")
	if err != nil || !slices.Equal(names, []string{"a0", "a1", "a2", "a3", "a4"}) {
		t.Error(names, err)
	}
	all, err := d.Sandboxes(t.Context(), nobody, "acme-1")
	if err != nil || len(all) != len(want) {
		t.Fatal(all, err)
	}
	slices.SortFunc(all, func(a, b drivers.Sandbox) int { return cmp.Compare(a.Name, b.Name) })
	for n, one := range all {
		if one.State != want[n] || one.Template != "t" {
			t.Error(one, want[n])
		}
	}
	s.set(func() {
		s.fail = func(method, _ string) error { return status.Error(codes.Unavailable, "secret words") }
	})
	_, err = d.Sandboxes(t.Context(), nobody, "acme-1") // and never a part of the list as if it were all
	is(t, err, "NoAnswer", true)
}

// A sandbox's network policy is written before the sandbox runs. The start goes on after the call that asked for it, and no second one
// begins.
//
// Rule: SECURITY.md#what-counts
func TestAStart(t *testing.T) {
	s, d, _, _, _ := begin(t, serverName)
	short, cancel := context.WithCancel(t.Context())
	if up, err := d.Start(short, nobody, "acme-1", begins); up || err != nil {
		t.Fatal(up, err)
	}
	cancel()
	order := "make actor " + helper + ", make policy " + helper + ", resume " + helper
	testcluster.Eventually(t, func() error {
		if s.logged() != order {
			return fmt.Errorf("%s", s.logged())
		}
		return nil
	})
	for range 3 { // it doesn't begin a second one
		if up, err := d.Start(t.Context(), nobody, "acme-1", begins); up || err != nil {
			t.Fatal(up, err)
		}
	}
	s.answers <- nil
	if up, err := answered(t, d, begins); !up || err != nil {
		t.Fatal(up, err)
	}
	if up, err := d.Start(t.Context(), nobody, "acme-1", begins); !up || err != nil || s.logged() != order {
		t.Error(up, err, s.logged())
	}
}

// Each way that a start can fail gives the right reason, and says whether to try again. Without its network policy, a sandbox never
// starts.
func TestAStartThatFails(t *testing.T) {
	for _, c := range []struct {
		name   string
		answer error
		reason string
		again  bool
	}{
		{"no room", status.Error(codes.ResourceExhausted, "secret words"), "NoAnswer", true},
		{"it ends", status.Error(codes.Internal, "secret words"), "StartFailed", false},
		{"no answer", status.Error(codes.Unavailable, "secret words"), "NoAnswer", true},
		{"changed meanwhile", status.Error(codes.Aborted, "secret words"), "NoAnswer", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, d, _, _, _ := begin(t, serverName)
			s.answers <- c.answer
			_, err := answered(t, d, begins)
			is(t, err, c.reason, c.again)
			if c.reason == "StartFailed" { // it crashed, so it must go first
				_, err := answered(t, d, begins)
				is(t, err, "Crashed", false)
				if err := d.Remove(t.Context(), nobody, "acme-1", begins.Name); err != nil {
					t.Fatal(err)
				}
			}
			s.answers <- nil // the error came once, and the next call begins again
			if up, err := answered(t, d, begins); !up || err != nil {
				t.Error(up, err)
			}
		})
	}
	t.Run("too large for each worker, or crashed", func(t *testing.T) { // Substrate 1.1.0 has one code for both
		s, d, _, _, _ := begin(t, serverName)
		s.answers <- status.Error(codes.FailedPrecondition, "secret words")
		_, err := answered(t, d, begins)
		is(t, err, "NoAnswer", true)
		if !strings.Contains(err.Error(), "large enough") {
			t.Error(err)
		}
		s.set(func() { s.crashes = true })
		s.answers <- status.Error(codes.FailedPrecondition, "secret words")
		_, err = answered(t, d, begins)
		is(t, err, "StartFailed", false)
	})
	t.Run("not in time", func(t *testing.T) {
		_, d, _, _, _ := begin(t, serverName)
		slow := begins
		slow.Within = 300 * time.Millisecond
		_, err := answered(t, d, slow)
		is(t, err, "StartFailed", false)
		if !strings.Contains(err.Error(), "in time") { // the team looks for another fault than after a crash
			t.Error(err)
		}
	})
	t.Run("another template", func(t *testing.T) {
		s, d, _, _, _ := begin(t, serverName)
		s.set(func() {
			s.actors[helper] = &ateapi.Actor{Metadata: &ateapi.ResourceMetadata{Atespace: "acme-1", Name: begins.Name}, ActorTemplate: ref("acme-1", "another"), Status: &ateapi.ActorStatus{}}
		})
		_, err := d.Start(t.Context(), nobody, "acme-1", begins)
		is(t, err, "Refused", false)
		if s.logged() != "" {
			t.Error(s.logged())
		}
	})
	t.Run("no policy, so no start", func(t *testing.T) {
		s, d, _, _, _ := begin(t, serverName)
		s.set(func() {
			s.fail = func(method, _ string) error {
				if method == "make policy" {
					return status.Error(codes.Unavailable, "secret words")
				}
				return nil
			}
		})
		_, err := d.Start(t.Context(), nobody, "acme-1", begins)
		is(t, err, "NoAnswer", true)
		time.Sleep(100 * time.Millisecond)
		if strings.Contains(s.logged(), "resume") {
			t.Error(s.logged())
		}
	})
}

// The controller stopped in a start. The next one has the same sandbox, and goes on.
func TestANewControllerGoesOn(t *testing.T) {
	s, d, _, _, _ := begin(t, serverName)
	s.set(func() { s.lose = true }) // each answer is lost too
	for range 3 {
		_, err := d.Start(t.Context(), nobody, "acme-1", begins)
		if err != nil {
			is(t, err, "NoAnswer", true)
		}
	}
	s.set(func() { s.lose = false })
	next := New(nil)
	next.dial = d.dial
	defer func() { next.conn.Close() }()
	s.answers <- nil
	s.answers <- nil
	if up, err := answered(t, next, begins); !up || err != nil {
		t.Fatal(up, err)
	}
	if got := s.logged(); strings.Count(got, "make actor") != 1 || strings.Count(got, "make policy") != 1 {
		t.Error(got)
	}
}

// Another call that gives up the shared connection must not end a start.
func TestAStartHasItsOwnConnection(t *testing.T) {
	s, d, _, _, _ := begin(t, serverName)
	if _, err := d.Start(t.Context(), nobody, "acme-1", begins); err != nil {
		t.Fatal(err)
	}
	testcluster.Eventually(t, func() error {
		if !strings.Contains(s.logged(), "resume") {
			return fmt.Errorf("%s", s.logged())
		}
		return nil
	})
	conn, _ := d.connection()
	d.drop(conn)
	s.answers <- nil
	if up, err := answered(t, d, begins); !up || err != nil || strings.Contains(s.logged(), "left") {
		t.Error(up, err, s.logged())
	}
}

// A removal takes the sandbox and its network policy away, also in the middle of a start. The next start has nothing of the old one.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestARemoval(t *testing.T) {
	s, d, _, _, _ := begin(t, serverName)
	if _, err := d.Start(t.Context(), nobody, "acme-1", begins); err != nil { // it's still starting
		t.Fatal(err)
	}
	for range 2 {
		if err := d.Remove(t.Context(), nobody, "acme-1", begins.Name); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.actors)+len(s.policies)+len(d.starts) != 0 {
		t.Error(s.actors, s.policies, d.starts)
	}
	s.answers <- nil // the start that was cut off isn't told as an error of the next one
	if up, err := answered(t, d, begins); !up || err != nil {
		t.Error(up, err)
	}
}

// A sandbox's network policy has exactly the hosts and ports of the list, and names each Secret without its value. No list means that it
// reaches nothing. Another's change isn't written over.
//
// Rule: SECURITY.md#what-counts
func TestWhatItMayReach(t *testing.T) {
	s, d, _, _, _ := begin(t, serverName)
	is(t, d.Limit(t.Context(), nobody, "acme-1", begins.Name, nil), "NoAnswer", true) // no such sandbox
	s.answers <- nil
	if up, err := answered(t, d, begins); !up || err != nil {
		t.Fatal(up, err)
	}
	only := []drivers.Reach{broker,
		{Hosts: []string{"traces.example.net"}, Ports: []int{8443, 443}, Add: []drivers.Added{{Header: "Authorization", Prefix: "Basic ", Secret: &drivers.SecretKey{Namespace: "acme", Name: "traces", Key: "basic"}}}},
		{Hosts: []string{"files.acme.svc"}, Plain: true}, {Hosts: []string{"other.acme.svc.cluster.local"}, Plain: true, Ports: []int{8080}}}
	for range 2 {
		if err := d.Limit(t.Context(), nobody, "acme-1", begins.Name, only); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(s.logged(), "change policy"); n != 1 {
		t.Error("changed", n)
	}
	rules := s.policies[helper].Rules
	proof, secret := rules[0].GetHttps().GetEffects().GetReplaceHeaders()[0], rules[1].GetHttps().GetEffects().GetReplaceHeaders()[0]
	if len(rules) != 4 || proof.Header != "Authorization" || proof.Prefix != "Bearer " || !slices.Equal(proof.ActorJwt.GetAudiences(), []string{"loopstrata-broker"}) || proof.CredentialUri != "" ||
		!slices.Equal(rules[0].GetHttps().Ports.Numbers, []int32{443}) {
		t.Error(rules)
	}
	if secret.CredentialUri != "ate-secret://k8s.io/default/acme/traces/basic" || secret.ActorJwt != nil || !slices.Equal(rules[1].GetHttps().Ports.Numbers, []int32{443, 8443}) {
		t.Error(rules[1])
	}
	// A host in the cluster needs both of its names.
	if plain := rules[2].GetHttp(); !slices.Equal(plain.GetHostnames(), []string{"files.acme.svc", "files.acme.svc.cluster.local"}) || !slices.Equal(plain.GetPorts().GetNumbers(), []int32{80}) {
		t.Error(rules[2])
	}
	if plain := rules[3].GetHttp(); !slices.Equal(plain.GetHostnames(), []string{"other.acme.svc", "other.acme.svc.cluster.local"}) || !slices.Equal(plain.GetPorts().GetNumbers(), []int32{8080}) {
		t.Error(rules[3])
	}
	// Nothing at all is a policy too.
	if err := d.Limit(t.Context(), nobody, "acme-1", begins.Name, nil); err != nil || len(s.policies[helper].Rules) != 0 {
		t.Error(err, s.policies[helper])
	}
	// Somebody else changed it between the look and the write: it isn't written over.
	s.set(func() {
		s.fail = func(method, name string) error {
			if method == "change policy" {
				s.policies[name].Metadata.Version++
				s.fail = nil
			}
			return nil
		}
	})
	is(t, d.Limit(t.Context(), nobody, "acme-1", begins.Name, only), "NoAnswer", true)
	if err := d.Limit(t.Context(), nobody, "acme-1", begins.Name, only); err != nil || len(s.policies[helper].Rules) != 4 {
		t.Error(err)
	}
}

// The driver reads back what a sandbox may reach now. A rule that somebody else wrote is noticed.
func TestWhatItReachesNow(t *testing.T) {
	s, d, _, _, _ := begin(t, serverName)
	if has, err := d.Reaches(t.Context(), nobody, "acme-1", begins.Name); err != nil || len(has) != 0 {
		t.Error("one that isn't there", has, err)
	}
	only := []drivers.Reach{broker,
		{Hosts: []string{"traces.example.net", "*.example.org"}, Ports: []int{8443, 443}, Add: []drivers.Added{{Header: "Authorization", Prefix: "Basic ", Secret: &drivers.SecretKey{Namespace: "acme", Name: "traces", Key: "a.b"}}, {Header: "X-Two", Secret: &drivers.SecretKey{Namespace: "acme", Name: "two", Key: "k"}}}},
		{Hosts: []string{"files.acme.svc"}, Plain: true}}
	s.answers <- nil
	with := begins
	with.Only = only
	if up, err := answered(t, d, with); !up || err != nil {
		t.Fatal(up, err)
	}
	has, err := d.Reaches(t.Context(), nobody, "acme-1", begins.Name)
	if err != nil || len(has) != 3 || drivers.Loses(has, only) || drivers.Loses(only, has) {
		t.Errorf("it reaches %+v, %v", has, err)
	}
	for n := range only { // each part counts
		if less := slices.Delete(slices.Clone(only), n, n+1); !drivers.Loses(has, less) {
			t.Error("nothing is lost without", only[n])
		}
	}
	// Somebody else wrote a rule that this driver can't say.
	s.set(func() { s.policies[helper].Rules = append(s.policies[helper].Rules, &ateapi.EgressRule{}) })
	if has, err = d.Reaches(t.Context(), nobody, "acme-1", begins.Name); err != nil || !drivers.Loses(has, only) {
		t.Errorf("another's rule isn't seen: %+v, %v", has, err)
	}
}

// A stopped sandbox stays in the list, and can start again. A lost answer is tried again.
func TestAStop(t *testing.T) {
	s, d, _, _, _ := begin(t, serverName)
	is(t, d.Stop(t.Context(), nobody, "acme-1", begins.Name), "Refused", false) // there's none
	s.answers <- nil
	if up, err := answered(t, d, begins); !up || err != nil {
		t.Fatal(up, err)
	}
	for range 2 {
		if err := d.Stop(t.Context(), nobody, "acme-1", begins.Name); err != nil {
			t.Fatal(err)
		}
	}
	all, err := d.Sandboxes(t.Context(), nobody, "acme-1")
	if err != nil || len(all) != 1 || all[0].State != drivers.Stopped {
		t.Error(all, err)
	}
	s.answers <- nil
	if up, err := answered(t, d, begins); !up || err != nil || strings.Count(s.logged(), "resume") != 2 {
		t.Error("it doesn't start again", up, err, s.logged())
	}
	s.set(func() { s.lose = true })
	is(t, d.Stop(t.Context(), nobody, "acme-1", begins.Name), "NoAnswer", true)
}

// The log is the record of what the controller did here: a line for each change, and none if there was nothing to do.
//
// Rule: docs/CONTROLLER.md#the-log-of-changes
func TestEachChangeIsInTheLog(t *testing.T) {
	s, d, _, _, _ := begin(t, serverName)
	ctx, lines := testlog.Into(t.Context())
	do := func(want string, does func() error) {
		t.Helper()
		before := len(lines())
		if err := does(); err != nil {
			t.Fatal(err)
		}
		var got []string
		testcluster.Eventually(t, func() error { // a start goes on by itself
			if got = lines()[before:]; want != "" && len(got) == 0 {
				return errors.New("no line yet: " + want)
			}
			return nil
		})
		if text := strings.Join(got, "\n"); len(got) > 1 && want != "" && !strings.Contains(want, ";") || want == "" && len(got) > 0 {
			t.Errorf("%q gave\n%s", want, text)
		}
		for one := range strings.SplitSeq(want, ";") {
			if !strings.Contains(strings.Join(got, "\n"), one) {
				t.Errorf("no %q in %q", one, got)
			}
		}
	}
	template := drivers.Template{Name: begins.Template, Image: "x", Port: 8080, Ready: "/readyz", Within: time.Second, Env: map[string]string{"A": "a value that isn't logged"}}
	make := func() error { return d.KeepTemplate(ctx, nobody, "acme-1", template) }
	do("make a template: "+helper, make)
	do("", make)
	limit := func() error { return d.Limit(ctx, nobody, "acme-1", begins.Name, begins.Only) }
	do("make a sandbox: "+helper+";write an egress policy: "+helper, func() error { _, err := d.Start(ctx, nobody, "acme-1", begins); return err })
	do("start a sandbox: "+helper, func() error { s.answers <- nil; return nil })
	do("", limit)
	do("", func() error { _, err := d.Start(ctx, nobody, "acme-1", begins); return err })
	do("suspend a sandbox: "+helper, func() error { return d.Stop(ctx, nobody, "acme-1", begins.Name) })
	remove := func() error { return d.Remove(ctx, nobody, "acme-1", begins.Name) }
	do("delete a sandbox: "+helper, remove)
	do("", remove)
	gone := func() error { return d.RemoveTemplate(ctx, nobody, "acme-1", begins.Template) }
	do("delete a template: "+helper, gone)
	do("", gone)
	if text := strings.Join(lines(), "\n"); strings.Contains(text, "isn't logged") {
		t.Error(text)
	}
}

// With --debug, each call to Substrate has a line, also the start, which goes on by itself. None has the value of a setting.
//
// Rule: docs/CONTROLLER.md#to-find-a-fault-in-a-driver
func TestEachCallIsInTheDebugLog(t *testing.T) {
	s, d, _, _, _ := begin(t, serverName)
	ctx, lines := testlog.Debug(t.Context())
	template := drivers.Template{Name: begins.Template, Image: "x", Port: 8080, Ready: "/readyz", Within: time.Second, Env: map[string]string{"A": "a value that isn't logged"}}
	if err := d.KeepTemplate(ctx, nobody, "acme-1", template); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Start(ctx, nobody, "acme-1", begins); err != nil {
		t.Fatal(err)
	}
	s.answers <- nil
	testcluster.Eventually(t, func() error {
		text := strings.Join(lines(), "\n")
		for _, want := range []string{`"call":"make a template"`, `"call":"read a sandbox","answer":"NotFound"`, `"call":"start the sandbox acme-1/` + begins.Name + `","answer":"OK"`} {
			if !strings.Contains(text, want) {
				return errors.New("no " + want + " in\n" + text)
			}
		}
		return nil
	})
	if text := strings.Join(lines(), "\n"); strings.Contains(text, "isn't logged") {
		t.Error(text)
	}
}
