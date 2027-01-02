package substrate

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	ateapi "go.ate.dev/substrate/api/ateapi/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"loopstrata.org/controller/drivers"
)

// This file has the controller's sandboxes, in this order: templates, actors, and what these may reach.
// docs/CONTROLLER.md#sandboxes-of-a-service has the reasons.
//
// Starting is the hard part. An agent can take minutes to start, and a loop can't wait for so long. Substrate also stops a start whose caller
// leaves. So Start begins the work apart from the caller, in a goroutine, and the next calls of Start look at how it goes:
//
//	Start, first call    make the actor, limit it, begin to resume it   ->  false
//	Start, next calls    it's still under way                           ->  false
//	Start, last call     the agent has answered                         ->  true, or the error
//
// Driver.starts has what's under way. It's only in memory: a new controller finds the actor and begins again.

const (
	bundleDir, bundleFile = "/run/ate", "trust-bundle.pem" // where a sandbox finds the authorities to trust
	policyName            = "default"                      // the only name that an egress policy may have
	proofLasts            = 900                            // seconds. The gateway makes a new one before that
	longName              = ".cluster.local"               // the end of a Service's long name
)

// certificates are the variables that tell an agent's libraries which authorities to trust. The egress gateway ends each https connection with
// a certificate of its own authority, so without these none works. Go and OpenSSL read the first, Python's requests the second, Node the third.
var certificates = []string{"SSL_CERT_FILE", "REQUESTS_CA_BUNDLE", "NODE_EXTRA_CA_CERTS"}

// start is a sandbox's start that's under way, or how it ended.
type start struct {
	cancel context.CancelFunc // ends it early
	done   chan struct{}      // closed at the end
	err    error              // once done is closed
}

// ref names an object in an atespace.
func ref(space, name string) *ateapi.ObjectRef { return &ateapi.ObjectRef{Atespace: space, Name: name} }

// --- templates ---

// KeepTemplate makes an ActorTemplate. One that's there must have what's asked for. What this driver adds may differ: another version made it.
func (d *Driver) KeepTemplate(ctx context.Context, _ drivers.Provider, space string, t drivers.Template) error {
	for _, name := range certificates {
		if _, is := t.Env[name]; is {
			return drivers.Refused("the variable %s is Substrate's driver's own", name)
		}
	}
	var there *ateapi.ActorTemplate
	err := d.call(ctx, func(ctx context.Context, api ateapi.ControlClient) (err error) {
		there, err = api.GetActorTemplate(ctx, &ateapi.GetActorTemplateRequest{ActorTemplate: ref(space, t.Name)})
		return unless(err, codes.NotFound)
	}, "to read a template")
	if err != nil {
		return err
	}
	if there.GetMetadata() == nil {
		return d.change(ctx, func(ctx context.Context, api ateapi.ControlClient) (bool, error) {
			_, err := api.CreateActorTemplate(ctx, &ateapi.CreateActorTemplateRequest{ActorTemplate: templateOf(space, t)})
			if status.Code(err) == codes.AlreadyExists { // made meanwhile: the next call looks at it
				return false, status.Error(codes.Aborted, "")
			}
			return true, err
		}, "to make a template", space+"/"+t.Name)
	}
	// Compare the two without what differs for another reason: the product's own fields, and what this driver adds.
	want, is := templateOf(space, t), proto.CloneOf(there)
	for _, one := range []*ateapi.ActorTemplate{want, is} {
		one.Metadata, one.Status = nil, nil
		one.Volumes = nil
		for _, c := range one.Containers {
			c.VolumeMounts = nil
			c.Env = slices.DeleteFunc(c.Env, func(e *ateapi.EnvVar) bool { return slices.Contains(certificates, e.GetName()) })
			slices.SortFunc(c.Env, func(a, b *ateapi.EnvVar) int { return strings.Compare(a.GetName(), b.GetName()) })
		}
	}
	if !proto.Equal(want, is) {
		return drivers.Refused("there's another template with the name %s", t.Name)
	}
	return nil
}

// templateOf is a template in Substrate's form. It adds the authorities that the agent must trust: certificates says why.
func templateOf(space string, t drivers.Template) *ateapi.ActorTemplate {
	env := maps.Clone(t.Env)
	if env == nil {
		env = map[string]string{}
	}
	for _, name := range certificates {
		env[name] = bundleDir + "/" + bundleFile
	}
	c := &ateapi.Container{Name: "agent", Image: t.Image,
		WakeupProbe:  &ateapi.WakeupProbe{HttpGet: &ateapi.HttpGetAction{Path: t.Ready, Port: int32(t.Port)}, TimeoutSeconds: int32(t.Within / time.Second)},
		VolumeMounts: []*ateapi.VolumeMount{{Name: "system-info", MountPath: bundleDir}}}
	for _, name := range slices.Sorted(maps.Keys(env)) {
		c.Env = append(c.Env, &ateapi.EnvVar{Name: name, Value: env[name]})
	}
	return &ateapi.ActorTemplate{
		Metadata:   &ateapi.ResourceMetadata{Atespace: space, Name: t.Name},
		Containers: []*ateapi.Container{c},
		Volumes: []*ateapi.Volume{{Name: "system-info", SystemInfo: &ateapi.SystemInfoVolumeSource{DataSources: []*ateapi.SystemInfoDataSource{{
			TrustBundle: &ateapi.TrustBundleDataSource{Names: []string{"egress-mitm.ate.dev", "system-roots.ate.dev"}, Path: bundleFile}}}}}},
		// The first sandbox of a warm snapshot has no egress policy, so an agent that needs the network to start would fail there.
		SnapshotConfig: &ateapi.SnapshotConfig{PreferredFidelity: ateapi.SnapshotFidelity_SNAPSHOT_FIDELITY_MEMORY,
			GoldenSnapshotConfig: &ateapi.GoldenSnapshotConfig{Mode: ateapi.GoldenSnapshotMode_GOLDEN_SNAPSHOT_MODE_DISABLED}},
		Resources: &ateapi.ResourceRequirements{Limits: &ateapi.Resources{CpuMillicores: t.CPU, MemoryBytes: t.Memory}},
	}
}

// Templates gives the names of an atespace's templates.
func (d *Driver) Templates(ctx context.Context, _ drivers.Provider, space string) (names []string, err error) {
	err = d.pages(ctx, "to list templates", func(ctx context.Context, api ateapi.ControlClient, o *ateapi.ListOptions) (string, error) {
		page, err := api.ListActorTemplates(ctx, &ateapi.ListActorTemplatesRequest{Atespace: space, Options: o})
		for _, t := range page.GetActorTemplates() {
			names = append(names, t.GetMetadata().GetName())
		}
		return page.GetNextPageToken(), err
	})
	return names, err
}

// RemoveTemplate deletes a template.
func (d *Driver) RemoveTemplate(ctx context.Context, _ drivers.Provider, space, name string) error {
	return d.change(ctx, func(ctx context.Context, api ateapi.ControlClient) (bool, error) {
		_, err := api.DeleteActorTemplate(ctx, &ateapi.DeleteActorTemplateRequest{ActorTemplate: ref(space, name)})
		return done(err, codes.NotFound)
	}, "to delete a template", space+"/"+name)
}

// --- sandboxes ---

// Sandboxes gives an atespace's actors.
func (d *Driver) Sandboxes(ctx context.Context, _ drivers.Provider, space string) (all []drivers.Sandbox, err error) {
	err = d.pages(ctx, "to list sandboxes", func(ctx context.Context, api ateapi.ControlClient, o *ateapi.ListOptions) (string, error) {
		page, err := api.ListActors(ctx, &ateapi.ListActorsRequest{Atespace: space, Options: o})
		for _, a := range page.GetActors() {
			all = append(all, drivers.Sandbox{Name: a.GetMetadata().GetName(), Template: a.GetActorTemplate().GetName(), State: stateOf(a)})
		}
		return page.GetNextPageToken(), err
	})
	return all, err
}

// stateOf is an actor's state in our words. All that isn't named here doesn't run.
func stateOf(a *ateapi.Actor) drivers.SandboxState {
	switch a.GetStatus().GetState() {
	case ateapi.ActorState_ACTOR_STATE_RUNNING:
		return drivers.Running
	case ateapi.ActorState_ACTOR_STATE_RESUMING:
		return drivers.Starting
	case ateapi.ActorState_ACTOR_STATE_CRASHED:
		return drivers.Crashed
	case ateapi.ActorState_ACTOR_STATE_DELETING:
		return drivers.Leaving
	}
	return drivers.Stopped
}

// Start makes an actor, gives it its egress policy, and resumes it. The top of this file says why it doesn't wait.
func (d *Driver) Start(ctx context.Context, _ drivers.Provider, space string, s drivers.Start) (bool, error) {
	// 1. Is a start of an earlier call under way, or did it fail? One that went well is found running below.
	underWay, err := d.lastStart(space, s.Name)
	if underWay || err != nil {
		return false, err
	}
	// 2. Find the actor, or make it. It must be one that can be started.
	a, err := d.keepActor(ctx, space, s)
	if err != nil {
		return false, err
	}
	if a.GetActorTemplate().GetName() != s.Template || a.GetActorTemplate().GetAtespace() != space {
		return false, drivers.Refused("the sandbox %s is of another template", s.Name)
	}
	switch stateOf(a) {
	case drivers.Crashed:
		return false, &drivers.Error{Reason: "Crashed", Message: "the sandbox " + s.Name + " has crashed"}
	case drivers.Leaving:
		return false, drivers.TryAgain("the sandbox %s is being deleted", s.Name)
	}
	// 3. Limit what it may reach, before it runs. Without a policy it reaches nothing.
	if err := d.Limit(ctx, drivers.Provider{}, space, s.Name, s.Only); err != nil {
		return false, err
	}
	if stateOf(a) == drivers.Running {
		return true, nil
	}
	// 4. Begin to resume it, and don't wait.
	d.beginStart(ctx, space, s)
	return false, nil
}

// lastStart looks at the start that an earlier call began. If that has ended, it's forgotten, and its error is given this once.
func (d *Driver) lastStart(space, name string) (underWay bool, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	last := d.starts[space+"/"+name]
	if last == nil {
		return false, nil
	}
	select {
	case <-last.done:
		delete(d.starts, space+"/"+name)
		return false, last.err
	default:
		return true, nil
	}
}

// keepActor reads a sandbox's actor, and makes it if there's none. A new one doesn't run yet.
func (d *Driver) keepActor(ctx context.Context, space string, s drivers.Start) (a *ateapi.Actor, err error) {
	err = d.call(ctx, func(ctx context.Context, api ateapi.ControlClient) (err error) {
		a, err = api.GetActor(ctx, &ateapi.GetActorRequest{Actor: ref(space, s.Name)})
		return unless(err, codes.NotFound)
	}, "to read a sandbox")
	if err != nil || a.GetMetadata() != nil {
		return a, err
	}
	err = d.change(ctx, func(ctx context.Context, api ateapi.ControlClient) (_ bool, err error) {
		a, err = api.CreateActor(ctx, &ateapi.CreateActorRequest{Actor: &ateapi.Actor{Metadata: &ateapi.ResourceMetadata{Atespace: space, Name: s.Name}, ActorTemplate: ref(space, s.Template)}})
		if status.Code(err) == codes.AlreadyExists { // made meanwhile: the next call looks at it
			return false, status.Error(codes.Aborted, "")
		}
		return true, err
	}, "to make a sandbox", space+"/"+s.Name)
	return a, err
}

// beginStart resumes an actor in a goroutine, which goes on after ctx ends. lastStart finds how it went.
func (d *Driver) beginStart(ctx context.Context, space string, s drivers.Start) {
	key := space + "/" + s.Name
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.starts[key] != nil { // another call was faster
		return
	}
	apart, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.Within)
	begun := &start{cancel: cancel, done: make(chan struct{})}
	d.starts[key] = begun
	go func() {
		defer close(begun.done)
		defer cancel()
		begun.err = d.resume(apart, space, s.Name)
		if e, ours := errors.AsType[*drivers.Error](begun.err); ours && e.Reason == "StartFailed" { // it was started all the same
			drivers.Changed(apart, "substrate", "start a sandbox, whose agent didn't answer: "+key, nil)
		} else {
			drivers.Changed(apart, "substrate", "start a sandbox: "+key, begun.err)
		}
	}()
}

// resume returns once the agent has answered. It has a connection of its own: another call that gives the shared one up would end this start.
func (d *Driver) resume(ctx context.Context, space, name string) (err error) {
	began, code := time.Now(), codes.Unavailable
	defer func() {
		drivers.Called(ctx, "substrate", "start the sandbox "+space+"/"+name, began, code.String(), err)
	}()
	conn, err := d.dial()
	if err != nil {
		return drivers.TryAgain("Substrate's API can't be called: look at the controller's certificate for it")
	}
	defer conn.Close()
	_, failed := ateapi.NewControlClient(conn).ResumeActor(ctx, &ateapi.ResumeActorRequest{Actor: ref(space, name)})
	switch code = status.Code(failed); code {
	case codes.OK:
		return nil
	case codes.ResourceExhausted:
		return drivers.TryAgain("no worker of Substrate's has room for the sandbox %s", name)
	case codes.Unavailable, codes.Canceled:
		return drivers.TryAgain("Substrate's API gave no answer to start the sandbox %s, with the code %s", name, code)
	case codes.Unauthenticated, codes.PermissionDenied:
		return drivers.Refused("Substrate's API refuses to start the sandbox %s, with the code %s", name, code)
	case codes.DeadlineExceeded:
		return &drivers.Error{Reason: "StartFailed", Message: "the agent in the sandbox " + name + " didn't answer in time"}
	default:
		if !d.crashed(ctx, space, name) {
			switch code {
			case codes.Aborted: // somebody else changed it at the same time
				return drivers.TryAgain("the start of the sandbox %s was interrupted", name)
			case codes.FailedPrecondition: // it's larger than each worker, even an empty one. Its image isn't at fault
				return drivers.TryAgain("no worker of Substrate's is large enough for the sandbox %s, or it was changed meanwhile. A larger worker, or less CPU or memory for the agent, would help", name)
			}
		}
		return &drivers.Error{Reason: "StartFailed", Message: "the sandbox " + name + " didn't start, with the code " + code.String() + ". Its image, or the agent in it, is the usual cause"}
	}
}

// crashed asks Substrate whether an actor has crashed. If nobody knows, it's false.
func (d *Driver) crashed(ctx context.Context, space, name string) bool {
	var a *ateapi.Actor
	err := d.call(ctx, func(ctx context.Context, api ateapi.ControlClient) (err error) {
		a, err = api.GetActor(ctx, &ateapi.GetActorRequest{Actor: ref(space, name)})
		return err
	}, "to read a sandbox")
	return err == nil && stateOf(a) == drivers.Crashed
}

// Stop suspends an actor. Substrate closes its connections before it makes the snapshot. One that's suspended already stays as it is.
func (d *Driver) Stop(ctx context.Context, _ drivers.Provider, space, name string) error {
	return d.change(ctx, func(ctx context.Context, api ateapi.ControlClient) (bool, error) {
		_, err := api.SuspendActor(ctx, &ateapi.SuspendActorRequest{Actor: ref(space, name), Options: &ateapi.SuspendOptions{Mode: ateapi.DurabilityMode_DURABILITY_MODE_SYNCHRONOUS}})
		return true, err
	}, "to suspend a sandbox", space+"/"+name)
}

// Remove deletes an actor, and with it its egress policy.
func (d *Driver) Remove(ctx context.Context, _ drivers.Provider, space, name string) error {
	d.mu.Lock()
	under := d.starts[space+"/"+name]
	d.mu.Unlock()
	if under != nil { // it holds the actor's lease, so the delete would wait for it
		under.cancel()
		select {
		case <-under.done:
		case <-ctx.Done():
			return drivers.TryAgain("the start of the sandbox %s hasn't ended yet", name)
		}
	}
	if err := d.change(ctx, func(ctx context.Context, api ateapi.ControlClient) (bool, error) {
		_, err := api.DeleteActor(ctx, &ateapi.DeleteActorRequest{Actor: ref(space, name)})
		return done(err, codes.NotFound)
	}, "to delete a sandbox", space+"/"+name); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.starts[space+"/"+name] == under {
		delete(d.starts, space+"/"+name)
	}
	return nil
}

// --- what a sandbox may reach ---

// policy is an actor's egress policy. It has no metadata if there's none.
func (d *Driver) policy(ctx context.Context, space, name string) (there *ateapi.EgressPolicy, err error) {
	err = d.call(ctx, func(ctx context.Context, api ateapi.ControlClient) (err error) {
		there, err = api.GetActorEgressPolicy(ctx, &ateapi.GetActorEgressPolicyRequest{Actor: ref(space, name), Name: policyName})
		return unless(err, codes.NotFound)
	}, "to read an egress policy")
	return there, err
}

// Reaches reads an actor's egress policy back. A rule that this driver never writes is a host that nobody asks for.
func (d *Driver) Reaches(ctx context.Context, _ drivers.Provider, space, name string) (all []drivers.Reach, err error) {
	there, err := d.policy(ctx, space, name)
	if err != nil {
		return nil, err
	}
	for _, rule := range there.GetRules() {
		one := reachOf(rule)
		if back := rulesOf([]drivers.Reach{one}); !proto.Equal(back[0], rule) {
			one = drivers.Reach{Hosts: []string{"a rule that Loopstrata didn't write"}}
		}
		all = append(all, one)
	}
	return all, nil
}

// secretsAt is how Substrate names a key of a Secret: this, and then `<namespace>/<name>/<key>`.
const secretsAt = "ate-secret://k8s.io/default/"

// reachOf reads one rule of an egress policy back. It's rulesOf the other way round.
func reachOf(rule *ateapi.EgressRule) (r drivers.Reach) {
	var ports []int32
	var effects *ateapi.HttpRuleEffects
	if plain := rule.GetHttp(); plain != nil {
		r.Plain, r.Hosts, ports, effects = true, plain.GetHostnames(), plain.GetPorts().GetNumbers(), plain.GetEffects()
	} else {
		r.Hosts, ports, effects = rule.GetHttps().GetHostnames(), rule.GetHttps().GetPorts().GetNumbers(), rule.GetHttps().GetEffects()
	}
	for _, p := range ports {
		r.Ports = append(r.Ports, int(p))
	}
	for _, h := range effects.GetReplaceHeaders() {
		add := drivers.Added{Header: h.GetHeader(), Prefix: h.GetPrefix()}
		if at := strings.SplitN(strings.TrimPrefix(h.GetCredentialUri(), secretsAt), "/", 3); len(at) == 3 {
			add.Secret = &drivers.SecretKey{Namespace: at[0], Name: at[1], Key: at[2]}
		} else if to := h.GetActorJwt().GetAudiences(); len(to) == 1 {
			add.Proof = to[0]
		}
		r.Add = append(r.Add, add)
	}
	return r
}

// Limit writes an actor's egress policy, if it isn't as asked.
func (d *Driver) Limit(ctx context.Context, _ drivers.Provider, space, name string, only []drivers.Reach) error {
	want := &ateapi.EgressPolicy{Metadata: &ateapi.ResourceMetadata{Atespace: space, Name: policyName}, Rules: rulesOf(only)}
	there, err := d.policy(ctx, space, name)
	if err != nil {
		return err
	}
	if there.GetMetadata() != nil && proto.Equal(&ateapi.EgressPolicy{Rules: there.Rules}, &ateapi.EgressPolicy{Rules: want.Rules}) {
		return nil
	}
	return d.change(ctx, func(ctx context.Context, api ateapi.ControlClient) (_ bool, err error) {
		if there.GetMetadata() == nil {
			_, err = api.CreateActorEgressPolicy(ctx, &ateapi.CreateActorEgressPolicyRequest{Actor: ref(space, name), EgressPolicy: want})
		} else {
			want.Metadata.Uid, want.Metadata.Version = there.Metadata.Uid, there.Metadata.Version // nobody else's change is lost
			_, err = api.UpdateActorEgressPolicy(ctx, &ateapi.UpdateActorEgressPolicyRequest{Actor: ref(space, name), EgressPolicy: want})
		}
		switch status.Code(err) {
		case codes.AlreadyExists, codes.NotFound: // it, or its sandbox, came or went since the look
			return false, status.Error(codes.Aborted, "")
		}
		return true, err
	}, "to write an egress policy", space+"/"+name)
}

// rulesOf is what a sandbox may reach as the rules of an egress policy, one for each Reach. The hosts and the ports are in order, so that the same
// list always gives the same rules.
func rulesOf(only []drivers.Reach) []*ateapi.EgressRule {
	var out []*ateapi.EgressRule
	for _, r := range only {
		hosts, ports, effects := hostsOf(r), &ateapi.Ports{Numbers: portsOf(r)}, effectsOf(r)
		if r.Plain {
			out = append(out, &ateapi.EgressRule{Http: &ateapi.HttpRule{Hostnames: hosts, Ports: ports, Effects: effects}})
		} else {
			out = append(out, &ateapi.EgressRule{Https: &ateapi.HttpsRule{Hostnames: hosts, Ports: ports, Effects: effects}})
		}
	}
	return out
}

// hostsOf is the hosts of a rule. A Service in the cluster gets both its names: the sandbox's DNS looks it up by the long one, and the request has
// the one that the agent used.
func hostsOf(r drivers.Reach) []string {
	var hosts []string
	for _, h := range r.Hosts {
		hosts = append(hosts, h)
		if strings.HasSuffix(h, ".svc") {
			hosts = append(hosts, h+longName)
		} else if strings.HasSuffix(h, ".svc"+longName) {
			hosts = append(hosts, strings.TrimSuffix(h, longName))
		}
	}
	slices.Sort(hosts)
	return slices.Compact(hosts)
}

// portsOf is the ports of a rule: those that are given, or the usual one of http or https.
func portsOf(r drivers.Reach) []int32 {
	var ports []int32
	for _, p := range r.Ports {
		ports = append(ports, int32(p))
	}
	if len(ports) == 0 && r.Plain {
		ports = []int32{80}
	} else if len(ports) == 0 {
		ports = []int32{443}
	}
	slices.Sort(ports)
	return ports
}

// effectsOf is the headers that are replaced outside the sandbox, or nil if there are none. Each value comes from a Secret, or proves which sandbox
// calls.
func effectsOf(r drivers.Reach) *ateapi.HttpRuleEffects {
	if len(r.Add) == 0 {
		return nil
	}
	effects := &ateapi.HttpRuleEffects{}
	for _, a := range r.Add {
		h := &ateapi.CredentialHeader{Header: a.Header, Prefix: a.Prefix}
		if a.Secret != nil {
			h.CredentialUri = secretsAt + a.Secret.Namespace + "/" + a.Secret.Name + "/" + a.Secret.Key
		} else {
			h.ActorJwt = &ateapi.ActorJwtSource{Audiences: []string{a.Proof}, ExpirationSeconds: proofLasts}
		}
		effects.ReplaceHeaders = append(effects.ReplaceHeaders, h)
	}
	return effects
}

// --- calls ---

// unless is the error, or nil if it has this code.
func unless(err error, code codes.Code) error {
	if status.Code(err) == code {
		return nil
	}
	return err
}

// pages calls a list until its last page. A page can be empty and not be the last.
func (d *Driver) pages(ctx context.Context, what string, get func(context.Context, ateapi.ControlClient, *ateapi.ListOptions) (next string, err error)) error {
	for token := ""; ; {
		next := ""
		if err := d.call(ctx, func(ctx context.Context, api ateapi.ControlClient) (err error) {
			next, err = get(ctx, api, &ateapi.ListOptions{PageSize: 1000, PageToken: token})
			return err
		}, what); err != nil {
			return err
		}
		if next == "" {
			return nil
		}
		if next == token || ctx.Err() != nil {
			return drivers.TryAgain("Substrate's API gave no end %s", what)
		}
		token = next
	}
}
