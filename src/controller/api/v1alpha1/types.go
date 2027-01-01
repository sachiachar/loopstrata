// Code generated from src/schema/model.py by src/schema/generate.py. DO NOT EDIT.

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// Kinds is one of each kind, with its list.
var Kinds = []Kind{
	{&Platform{}, &PlatformList{}},
	{&Org{}, &OrgList{}},
	{&EgressProfile{}, &EgressProfileList{}},
	{&Model{}, &ModelList{}},
	{&Tool{}, &ToolList{}},
	{&Knowledge{}, &KnowledgeList{}},
	{&Memory{}, &MemoryList{}},
	{&AccessPolicy{}, &AccessPolicyList{}},
	{&Agent{}, &AgentList{}},
	{&Eval{}, &EvalList{}},
	{&Loop{}, &LoopList{}},
	{&Hold{}, &HoldList{}},
}

// Platform: The providers this platform uses, and which one it uses for what. One, named `default`.
type Platform struct {
	metav1.TypeMeta `json:",inline"`
	// Its name, its labels and the like.
	metav1.ObjectMeta `json:"metadata,omitzero"`
	// What people want.
	Spec PlatformSpec `json:"spec"`
	// What the controller found.
	Status PlatformStatus `json:"status,omitzero"`
}

type PlatformList struct {
	metav1.TypeMeta `json:",inline"`
	// Its version.
	metav1.ListMeta `json:"metadata,omitzero"`
	// The resources.
	Items []Platform `json:"items"`
}

func (o *Platform) DeepCopyObject() runtime.Object     { return deepCopy(o) }
func (o *PlatformList) DeepCopyObject() runtime.Object { return deepCopy(o) }
func (o *Platform) Head() *StatusHead                  { return &o.Status.StatusHead }

// Org: A customer. Its name is its namespace, and the name of what each provider keeps for it.
type Org struct {
	metav1.TypeMeta `json:",inline"`
	// Its name, its labels and the like.
	metav1.ObjectMeta `json:"metadata,omitzero"`
	// What people want.
	Spec OrgSpec `json:"spec"`
	// What the controller found.
	Status OrgStatus `json:"status,omitzero"`
}

type OrgList struct {
	metav1.TypeMeta `json:",inline"`
	// Its version.
	metav1.ListMeta `json:"metadata,omitzero"`
	// The resources.
	Items []Org `json:"items"`
}

func (o *Org) DeepCopyObject() runtime.Object     { return deepCopy(o) }
func (o *OrgList) DeepCopyObject() runtime.Object { return deepCopy(o) }
func (o *Org) Head() *StatusHead                  { return &o.Status.StatusHead }

// EgressProfile: Hosts a sandbox may reach besides the platform's own, and credentials added outside it. The security owner's.
type EgressProfile struct {
	metav1.TypeMeta `json:",inline"`
	// Its name, its labels and the like.
	metav1.ObjectMeta `json:"metadata,omitzero"`
	// What people want.
	Spec EgressProfileSpec `json:"spec"`
	// What the controller found.
	Status EgressProfileStatus `json:"status,omitzero"`
}

type EgressProfileList struct {
	metav1.TypeMeta `json:",inline"`
	// Its version.
	metav1.ListMeta `json:"metadata,omitzero"`
	// The resources.
	Items []EgressProfile `json:"items"`
}

func (o *EgressProfile) DeepCopyObject() runtime.Object     { return deepCopy(o) }
func (o *EgressProfileList) DeepCopyObject() runtime.Object { return deepCopy(o) }
func (o *EgressProfile) Head() *StatusHead                  { return &o.Status.StatusHead }

// Model: A model, at a provider's API. How an agent uses it is the Agent's to say, and no key is ever in a Model.
type Model struct {
	metav1.TypeMeta `json:",inline"`
	// Its name, its labels and the like.
	metav1.ObjectMeta `json:"metadata,omitzero"`
	// What people want.
	Spec ModelSpec `json:"spec"`
	// What the controller found.
	Status ModelStatus `json:"status,omitzero"`
}

type ModelList struct {
	metav1.TypeMeta `json:",inline"`
	// Its version.
	metav1.ListMeta `json:"metadata,omitzero"`
	// The resources.
	Items []Model `json:"items"`
}

func (o *Model) DeepCopyObject() runtime.Object     { return deepCopy(o) }
func (o *ModelList) DeepCopyObject() runtime.Object { return deepCopy(o) }
func (o *Model) Head() *StatusHead                  { return &o.Status.StatusHead }

// Tool: A capability published on the Org's tool gateway: `<tool>.<operation>` in these resources, `<tool>_<operation>` to models: a business API's operations, an MCP server, a Knowledge's search, a Memory or the code sandbox.
type Tool struct {
	metav1.TypeMeta `json:",inline"`
	// Its name, its labels and the like.
	metav1.ObjectMeta `json:"metadata,omitzero"`
	// What people want.
	Spec ToolSpec `json:"spec"`
	// What the controller found.
	Status ToolStatus `json:"status,omitzero"`
}

type ToolList struct {
	metav1.TypeMeta `json:",inline"`
	// Its version.
	metav1.ListMeta `json:"metadata,omitzero"`
	// The resources.
	Items []Tool `json:"items"`
}

func (o *Tool) DeepCopyObject() runtime.Object     { return deepCopy(o) }
func (o *ToolList) DeepCopyObject() runtime.Object { return deepCopy(o) }
func (o *Tool) Head() *StatusHead                  { return &o.Status.StatusHead }

// Knowledge: Documents agents may search. The controller keeps a dataset in step with the sources and publishes the Tool `knowledge-<name>` with one operation, `search`.
type Knowledge struct {
	metav1.TypeMeta `json:",inline"`
	// Its name, its labels and the like.
	metav1.ObjectMeta `json:"metadata,omitzero"`
	// What people want.
	Spec KnowledgeSpec `json:"spec"`
	// What the controller found.
	Status KnowledgeStatus `json:"status,omitzero"`
}

type KnowledgeList struct {
	metav1.TypeMeta `json:",inline"`
	// Its version.
	metav1.ListMeta `json:"metadata,omitzero"`
	// The resources.
	Items []Knowledge `json:"items"`
}

func (o *Knowledge) DeepCopyObject() runtime.Object     { return deepCopy(o) }
func (o *KnowledgeList) DeepCopyObject() runtime.Object { return deepCopy(o) }
func (o *Knowledge) Head() *StatusHead                  { return &o.Status.StatusHead }

// Memory: What agents remember about each user from one conversation to the next. The controller publishes the Tool `memory-<name>` with the operations `recall`, `remember` and `forget`, which reach only the memories of the user asking.
type Memory struct {
	metav1.TypeMeta `json:",inline"`
	// Its name, its labels and the like.
	metav1.ObjectMeta `json:"metadata,omitzero"`
	// What people want.
	Spec MemorySpec `json:"spec"`
	// What the controller found.
	Status MemoryStatus `json:"status,omitzero"`
}

type MemoryList struct {
	metav1.TypeMeta `json:",inline"`
	// Its version.
	metav1.ListMeta `json:"metadata,omitzero"`
	// The resources.
	Items []Memory `json:"items"`
}

func (o *Memory) DeepCopyObject() runtime.Object     { return deepCopy(o) }
func (o *MemoryList) DeepCopyObject() runtime.Object { return deepCopy(o) }
func (o *Memory) Head() *StatusHead                  { return &o.Status.StatusHead }

// AccessPolicy: Who may use which operation, and what each agent and service is granted, in one Org. One, named `default`. The security owner's.
type AccessPolicy struct {
	metav1.TypeMeta `json:",inline"`
	// Its name, its labels and the like.
	metav1.ObjectMeta `json:"metadata,omitzero"`
	// What people want.
	Spec AccessPolicySpec `json:"spec"`
	// What the controller found.
	Status AccessPolicyStatus `json:"status,omitzero"`
}

type AccessPolicyList struct {
	metav1.TypeMeta `json:",inline"`
	// Its version.
	metav1.ListMeta `json:"metadata,omitzero"`
	// The resources.
	Items []AccessPolicy `json:"items"`
}

func (o *AccessPolicy) DeepCopyObject() runtime.Object     { return deepCopy(o) }
func (o *AccessPolicyList) DeepCopyObject() runtime.Object { return deepCopy(o) }
func (o *AccessPolicy) Head() *StatusHead                  { return &o.Status.StatusHead }

// Agent: An agent: how it runs, what it needs, and how it's released and reached.
type Agent struct {
	metav1.TypeMeta `json:",inline"`
	// Its name, its labels and the like.
	metav1.ObjectMeta `json:"metadata,omitzero"`
	// What people want.
	Spec AgentSpec `json:"spec"`
	// What the controller found.
	Status AgentStatus `json:"status,omitzero"`
}

type AgentList struct {
	metav1.TypeMeta `json:",inline"`
	// Its version.
	metav1.ListMeta `json:"metadata,omitzero"`
	// The resources.
	Items []Agent `json:"items"`
}

func (o *Agent) DeepCopyObject() runtime.Object     { return deepCopy(o) }
func (o *AgentList) DeepCopyObject() runtime.Object { return deepCopy(o) }
func (o *Agent) Head() *StatusHead                  { return &o.Status.StatusHead }

// Eval: A test of agents: fixed questions with exact checks, or whole conversations graded by a model. Agents list the Evals that test them.
type Eval struct {
	metav1.TypeMeta `json:",inline"`
	// Its name, its labels and the like.
	metav1.ObjectMeta `json:"metadata,omitzero"`
	// What people want.
	Spec EvalSpec `json:"spec"`
	// What the controller found.
	Status EvalStatus `json:"status,omitzero"`
}

type EvalList struct {
	metav1.TypeMeta `json:",inline"`
	// Its version.
	metav1.ListMeta `json:"metadata,omitzero"`
	// The resources.
	Items []Eval `json:"items"`
}

func (o *Eval) DeepCopyObject() runtime.Object     { return deepCopy(o) }
func (o *EvalList) DeepCopyObject() runtime.Object { return deepCopy(o) }
func (o *Eval) Head() *StatusHead                  { return &o.Status.StatusHead }

// Loop: A business process run by agents: its goal, how it's measured, its stages, and when a person decides. Grants nothing.
type Loop struct {
	metav1.TypeMeta `json:",inline"`
	// Its name, its labels and the like.
	metav1.ObjectMeta `json:"metadata,omitzero"`
	// What people want.
	Spec LoopSpec `json:"spec"`
	// What the controller found.
	Status LoopStatus `json:"status,omitzero"`
}

type LoopList struct {
	metav1.TypeMeta `json:",inline"`
	// Its version.
	metav1.ListMeta `json:"metadata,omitzero"`
	// The resources.
	Items []Loop `json:"items"`
}

func (o *Loop) DeepCopyObject() runtime.Object     { return deepCopy(o) }
func (o *LoopList) DeepCopyObject() runtime.Object { return deepCopy(o) }
func (o *Loop) Head() *StatusHead                  { return &o.Status.StatusHead }

// Hold: An emergency stop for an Agent, a Loop or the whole Org. It lives outside git, takes effect at once, and can only stop things.
type Hold struct {
	metav1.TypeMeta `json:",inline"`
	// Its name, its labels and the like.
	metav1.ObjectMeta `json:"metadata,omitzero"`
	// What people want.
	Spec HoldSpec `json:"spec"`
	// What the controller found.
	Status HoldStatus `json:"status,omitzero"`
}

type HoldList struct {
	metav1.TypeMeta `json:",inline"`
	// Its version.
	metav1.ListMeta `json:"metadata,omitzero"`
	// The resources.
	Items []Hold `json:"items"`
}

func (o *Hold) DeepCopyObject() runtime.Object     { return deepCopy(o) }
func (o *HoldList) DeepCopyObject() runtime.Object { return deepCopy(o) }
func (o *Hold) Head() *StatusHead                  { return &o.Status.StatusHead }

type Secret struct {
	// The Secret's name.
	Name string `json:"name,omitzero"`
}

type Provider struct {
	// The driver that speaks to it. An open name, not a list: `<name>`, or `<domain>/<name>` for one made elsewhere.
	Driver string `json:"driver,omitzero"`
	// Its address, if the driver can't know it: https, or http for a Service in the cluster.
	URL string `json:"url,omitzero"`
	// The Secret that signs in to it, in the controller's namespace. The driver says which keys it holds. For a service that serves models, the model gateway uses it, and agents never see it.
	Credential *Secret `json:"credential,omitzero"`
	// For a gateway, or a code sandbox reached directly: the start of the audience of the tokens it accepts; the provider's name here if none. A gateway adds `-models` or `-tools`; a code sandbox adds nothing. No two providers may get the same audience.
	Audience string `json:"audience,omitzero"`
	// The driver's own settings, checked against the schema the driver publishes. Never a secret.
	Config map[string]any `json:"config,omitzero"`
}

type PlatformUse struct {
	// The identity provider users sign in with.
	Identity string `json:"identity,omitzero"`
	// The gateway every model call goes through.
	Models string `json:"models,omitzero"`
	// The gateway every tool call goes through, except to a code sandbox with `route: direct`. Needed for Tools, Knowledge and Memories.
	Tools string `json:"tools,omitzero"`
	// The knowledge base. Needed for Knowledge.
	Knowledge string `json:"knowledge,omitzero"`
	// What runs generated code. Needed for Tools with a `codeSandbox`.
	Code string `json:"code,omitzero"`
	// What runs the agents; Substrate, at its usual address, if none.
	Sandboxes string `json:"sandboxes,omitzero"`
	// Where conversations and runs are recorded, turn by turn, so that they outlive their sandbox. Needed for `session` and `task` Agents.
	History string `json:"history,omitzero"`
	// Where the audit record is kept. Needed for an Org's `audit`. Not the provider in `history`: whoever can read that one would read this one too.
	Audit string `json:"audit,omitzero"`
	// Where what agents remember about each user is kept. Needed for Memories.
	Memory string `json:"memory,omitzero"`
	// The database of Loops' runs and people's decisions. Needed for Loops and approvals.
	State string `json:"state,omitzero"`
}

type PlatformSpec struct {
	// Every product or service the platform uses, by a name of your choice.
	Providers map[string]Provider `json:"providers,omitzero"`
	// Which provider is used for what. One may serve several; leave out what you don't need.
	Use PlatformUse `json:"use,omitzero"`
	// The currency of every price and of every budget in money, as its ISO 4217 code.
	Currency string `json:"currency,omitzero"`
}

type PlatformStatusProvider struct {
	// Whether its driver accepts its settings and can reach it.
	Ready *bool `json:"ready,omitzero"`
	// Why not.
	Message string `json:"message,omitzero"`
	// What its driver can enforce, of the features in DRIVERS.md.
	Features []string `json:"features,omitzero"`
	// A gateway: the hash of the configuration that's live, as it reports.
	DeployedHash string `json:"deployedHash,omitzero"`
	// A gateway: when that was deployed (RFC 3339).
	DeployedAt string `json:"deployedAt,omitzero"`
}

type PlatformStatus struct {
	StatusHead `json:",inline"`
	// By the provider's name.
	Providers map[string]PlatformStatusProvider `json:"providers,omitzero"`
}

type OrgUse struct {
	// One of the Platform's `providers`.
	Identity string `json:"identity,omitzero"`
	// One of the Platform's `providers`.
	Models string `json:"models,omitzero"`
	// One of the Platform's `providers`.
	Tools string `json:"tools,omitzero"`
	// One of the Platform's `providers`.
	Knowledge string `json:"knowledge,omitzero"`
	// One of the Platform's `providers`.
	Code string `json:"code,omitzero"`
	// One of the Platform's `providers`.
	History string `json:"history,omitzero"`
	// One of the Platform's `providers`.
	Audit string `json:"audit,omitzero"`
	// One of the Platform's `providers`.
	Memory string `json:"memory,omitzero"`
}

type TraceStore struct {
	// The driver that speaks to it. An open name, not a list: `<name>`, or `<domain>/<name>` for one made elsewhere.
	Driver string `json:"driver,omitzero"`
	// Its address, if the driver can't know it: https, or http for a Service in the cluster.
	URL string `json:"url,omitzero"`
	// The Secret with the key that sends traces, in the controller's namespace. The driver says which keys it holds. No other Org may name the same Secret.
	Credential *Secret `json:"credential,omitzero"`
	// The driver's own settings, checked against the schema the driver publishes. Never a secret.
	Config map[string]any `json:"config,omitzero"`
}

type Rate struct {
	// Requests a minute.
	RequestsPerMinute int64 `json:"requestsPerMinute,omitzero"`
	// Model tokens a day, prompt and answer.
	ModelTokensPerDay int64 `json:"modelTokensPerDay,omitzero"`
}

type OrgLimits struct {
	// Agents.
	Agents *int64 `json:"agents,omitzero"`
	// Model tokens a day, all agents together.
	ModelTokensPerDay int64 `json:"modelTokensPerDay,omitzero"`
	// What all its model calls may cost in a calendar month (UTC), in the Platform's `currency`. Then every call is refused.
	CostPerMonth int64 `json:"costPerMonth,omitzero"`
	// Report it when this percentage of a limit is used.
	WarnAt int64 `json:"warnAt,omitzero"`
	// Per user of each agent, where the AccessPolicy gives none.
	PerUser *Rate `json:"perUser,omitzero"`
}

type OrgAudit struct {
	// `calls`: every call to a tool or a model, reads too, with who asked, and never what was said. `conversations`: also each message and reply, and what a tool was asked. That's personal data.
	Record string `json:"record,omitzero"`
	// How long a record is kept. A change counts for new records only. A Go duration: `30s`, `15m`, `168h`.
	Retain string `json:"retain,omitzero"`
	// The roles that may read it, each time with a reason. What they read is recorded too.
	Readers []string `json:"readers,omitzero"`
}

type OrgSpec struct {
	// Its name, for people; the Org's name if none.
	DisplayName string `json:"displayName,omitzero"`
	// The roles its users may have. Users and their roles are managed in the identity provider.
	Roles []string `json:"roles,omitzero"`
	// EgressProfiles for Agents that name none. The platform's own addresses need no profile.
	DefaultEgress []string `json:"defaultEgress,omitzero"`
	// Providers of its own, instead of the Platform's `use`: its own identity provider, or a gateway to itself.
	Use *OrgUse `json:"use,omitzero"`
	// Where the Org's traces go: a store of its own, which takes OpenTelemetry. None are kept if not given. Evals with `conversations` need one their framework can read.
	Traces *TraceStore `json:"traces,omitzero"`
	// Ceilings for the whole Org.
	Limits *OrgLimits `json:"limits,omitzero"`
	// What's recorded for an audit, outside every agent, so that no agent can change it or leave something out. Nothing if not given.
	Audit *OrgAudit `json:"audit,omitzero"`
}

type OrgStatus struct {
	StatusHead `json:",inline"`
	// Its namespace.
	Namespace string `json:"namespace,omitzero"`
	// By part (`identity`, `sandboxes`, `traces`): its organization, realm or tenant, and the like.
	Scopes map[string]string `json:"scopes,omitzero"`
}

type Destination struct {
	// Hosts.
	Hosts []string `json:"hosts,omitzero"`
	// Ports; 443 for https, 80 for http, if none.
	Ports []int64 `json:"ports,omitzero"`
}

type SecretKey struct {
	// The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile.
	Name string `json:"name,omitzero"`
	// The key in the Secret.
	Key string `json:"key,omitzero"`
}

type EgressProfileRuleCredential struct {
	// The header.
	Header string `json:"header,omitzero"`
	// Put before the credential, such as `Bearer `.
	Prefix *string `json:"prefix,omitzero"`
	// Where the credential is, in the controller's namespace. The Secret also names the Agent's Org and the rule's hosts. `{agent}` in its name is the Agent's name.
	Secret SecretKey `json:"secret,omitzero"`
}

type EgressProfileRule struct {
	// Destinations.
	HTTPS *Destination `json:"https,omitzero"`
	// Destinations.
	HTTP *Destination `json:"http,omitzero"`
	// A header whose value the egress gateway replaces with a credential.
	Credential *EgressProfileRuleCredential `json:"credential,omitzero"`
}

type EgressProfileSpec struct {
	// May name Services in the Org of the agent that uses it, and use plain http to them. No other host in the cluster.
	Internal *bool `json:"internal,omitzero"`
	// The rules.
	Rules []EgressProfileRule `json:"rules,omitzero"`
}

type EgressProfileStatus struct {
	StatusHead `json:",inline"`
	// How many Agents use it.
	UsedBy *int64 `json:"usedBy,omitzero"`
}

type ModelPrice struct {
	// Prompt tokens.
	Input float64 `json:"input"`
	// Prompt tokens read from the provider's cache; as `input` if none.
	CachedInput *float64 `json:"cachedInput,omitzero"`
	// Answer tokens, reasoning included. 0 for an embedding model.
	Output float64 `json:"output"`
}

type ModelSpec struct {
	// One of the Platform's `providers`: the service that serves it. Calls still go through the gateway in `use.models`.
	Provider string `json:"provider,omitzero"`
	// The model's name at the provider; the Model's name if none.
	Upstream string `json:"upstream,omitzero"`
	// The format it's called in, an open name: `openai-chat`, `openai-responses`, `anthropic-messages`, `openai-embeddings`. One ending in `-embeddings` is an embedding model, for services such as the knowledge base.
	API string `json:"api,omitzero"`
	// What a million tokens cost, in the Platform's `currency`. A budget in money needs it: without a price, calls would seem free.
	Price *ModelPrice `json:"price,omitzero"`
}

type ModelStatus struct {
	StatusHead `json:",inline"`
}

type BackendCredential struct {
	// The header.
	Header string `json:"header,omitzero"`
	// Put before the key.
	Prefix *string `json:"prefix,omitzero"`
	// The key, in the controller's namespace. Its annotation `loopstrata.org/org` must name the Org.
	Secret SecretKey `json:"secret,omitzero"`
}

type ToolBackendOpenAPI struct {
	// The OpenAPI document; operations are its operationIds.
	URL string `json:"url,omitzero"`
	// A key the gateway adds, for a backend that doesn't take the caller's token.
	Credential *BackendCredential `json:"credential,omitzero"`
}

type ToolBackendMCP struct {
	// Its address.
	URL string `json:"url,omitzero"`
	// A key the gateway adds, for a backend that doesn't take the caller's token.
	Credential *BackendCredential `json:"credential,omitzero"`
}

type ToolBackendKnowledge struct {
	// The Knowledge.
	Name string `json:"name,omitzero"`
}

type ToolBackendMemory struct {
	// The Memory.
	Name string `json:"name,omitzero"`
}

type ToolBackendCodeSandbox struct {
	// The language, one the driver offers.
	Language string `json:"language,omitzero"`
	// What the generated code may reach; nothing if empty.
	Hosts []string `json:"hosts,omitzero"`
	// How long its data is kept: `none`, or for one conversation.
	Keep string `json:"keep,omitzero"`
	// A run's time limit; the driver has a longest one. A Go duration: `30s`, `15m`, `168h`.
	Timeout string `json:"timeout,omitzero"`
	// How calls reach it: through the gateway in `use.tools`, or `direct`ly from the agent's sandbox, which saves a hop. The provider in `use.code` then checks the user's role and the agent's grant itself, so its driver must be able to.
	Route string `json:"route,omitzero"`
}

type ToolBackend struct {
	// A business API, from its OpenAPI document.
	OpenAPI *ToolBackendOpenAPI `json:"openapi,omitzero"`
	// An existing MCP server.
	MCP *ToolBackendMCP `json:"mcp,omitzero"`
	// A Knowledge's search. Set by the controller only.
	Knowledge *ToolBackendKnowledge `json:"knowledge,omitzero"`
	// A Memory's operations. Set by the controller only.
	Memory *ToolBackendMemory `json:"memory,omitzero"`
	// Generated code, run by the provider in `use.code`.
	CodeSandbox *ToolBackendCodeSandbox `json:"codeSandbox,omitzero"`
}

type ToolOperation struct {
	// Its name at the backend, where that has a dot or another character not allowed here.
	BackendName string `json:"backendName,omitzero"`
	// Overrides the backend's description.
	Description *string `json:"description,omitzero"`
	// What it does to the business: reads, changes something that can be undone, or changes something that can't. When nobody asked, an `irreversible` one needs a person's approval (AccessPolicy `approvals`).
	Effect string `json:"effect,omitzero"`
	// The operation of this Tool that undoes it.
	Undo string `json:"undo,omitzero"`
}

type ToolSpec struct {
	// What it does: models read it to choose tools.
	Description string `json:"description,omitzero"`
	// What serves it: exactly one.
	Backend ToolBackend `json:"backend,omitzero"`
	// Whose identity the backend sees: the user's, or the agent's own (the same for every user). A run nobody asked for can use only `agent` tools.
	ActsAs string `json:"actsAs,omitzero"`
	// The operations published, by the backend's name for them.
	Operations map[string]ToolOperation `json:"operations,omitzero"`
}

type ToolStatus struct {
	StatusHead `json:",inline"`
	// The operations the backend offers.
	Found []string `json:"found,omitzero"`
}

type Git struct {
	// The repository.
	Repo string `json:"repo,omitzero"`
	// The folder.
	Path *string `json:"path,omitzero"`
	// A branch, tag or commit.
	Ref *string `json:"ref,omitzero"`
	// A token, if the repository is private, in the controller's namespace. Its annotation `loopstrata.org/org` must name the Org.
	Credential *SecretKey `json:"credential,omitzero"`
}

type KnowledgeSourceBucket struct {
	// The bucket: `https://<endpoint>/<bucket>`.
	URL string `json:"url,omitzero"`
	// The prefix.
	Prefix *string `json:"prefix,omitzero"`
	// Its access keys, in the controller's namespace: the keys `accessKeyId` and `secretAccessKey`. Its annotation `loopstrata.org/org` must name the Org.
	Credential Secret `json:"credential,omitzero"`
}

type KnowledgeSource struct {
	// A folder in a git repository.
	Git *Git `json:"git,omitzero"`
	// A prefix in an S3-compatible bucket.
	Bucket *KnowledgeSourceBucket `json:"bucket,omitzero"`
}

type KnowledgeSpec struct {
	// What it holds: becomes the search tool's description.
	Description string `json:"description,omitzero"`
	// The sources.
	Sources []KnowledgeSource `json:"sources,omitzero"`
	// The Model that embeds them, granted to the service `knowledge-base`; the knowledge base's own if none.
	EmbeddingModel string `json:"embeddingModel,omitzero"`
	// The knowledge base driver's own settings, such as how documents are split. Checked against the schema it publishes.
	Config map[string]any `json:"config,omitzero"`
	// How often sources are checked for changes; at least 5m. A Go duration: `30s`, `15m`, `168h`.
	Refresh string `json:"refresh,omitzero"`
}

type KnowledgeStatus struct {
	StatusHead `json:",inline"`
	// The dataset's id in the knowledge base.
	Dataset string `json:"dataset,omitzero"`
	// Documents ingested.
	Documents *int64 `json:"documents,omitzero"`
	// Each source's revision last ingested.
	SourceRevisions []string `json:"sourceRevisions,omitzero"`
	// The Tool published: `knowledge-<name>`.
	Tool string `json:"tool,omitzero"`
}

type MemorySpec struct {
	// What belongs in it, and what doesn't: becomes part of the tool's description, which models go by.
	Description string `json:"description,omitzero"`
	// How long a memory is kept after it was written. Applies to those already stored too. A Go duration: `30s`, `15m`, `168h`.
	Retain string `json:"retain,omitzero"`
	// Memories kept for each user. Once there are this many, `remember` is refused until one is forgotten or expires. The driver has a most.
	Entries int64 `json:"entries,omitzero"`
}

type MemoryStatus struct {
	StatusHead `json:",inline"`
	// The Tool published: `memory-<name>`.
	Tool string `json:"tool,omitzero"`
	// Users it holds memories of.
	Users *int64 `json:"users,omitzero"`
	// Memories stored, all users together.
	Entries *int64 `json:"entries,omitzero"`
}

type RightsSet struct {
	// Operations, none of them `irreversible`: an agent is granted those by name, so a set withholds them.
	Tools []string `json:"tools,omitzero"`
	// Models.
	Models []string `json:"models,omitzero"`
	// EgressProfiles.
	Egress []string `json:"egress,omitzero"`
}

type Budget struct {
	// Model tokens a day.
	ModelTokensPerDay int64 `json:"modelTokensPerDay,omitzero"`
	// What its model calls may cost in a calendar month (UTC), in the Platform's `currency`. Every Model granted needs a `price`.
	CostPerMonth int64 `json:"costPerMonth,omitzero"`
	// Report it when this percentage of a limit is used.
	WarnAt int64 `json:"warnAt,omitzero"`
	// The Model every call goes to once it's spent; it must be granted too. If none, calls are refused.
	Then string `json:"then,omitzero"`
}

type AgentGrant struct {
	// Sets of this policy's `sets`.
	Sets []string `json:"sets,omitzero"`
	// The roles that may use this Agent; every role of the Org if none. `agent-proxy` checks it.
	Roles []string `json:"roles,omitzero"`
	// Operations.
	Tools []string `json:"tools,omitzero"`
	// Models.
	Models []string `json:"models,omitzero"`
	// EgressProfiles, besides the Org's `defaultEgress`, which needs no grant.
	Egress []string `json:"egress,omitzero"`
	// Per user of this agent; the Org's `limits.perUser` if none.
	PerUser *Rate `json:"perUser,omitzero"`
	// A ceiling, all users together.
	Budget *Budget `json:"budget,omitzero"`
}

type ServiceGrant struct {
	// Operations.
	Tools []string `json:"tools,omitzero"`
	// Models.
	Models []string `json:"models,omitzero"`
	// For the service as a whole.
	Rate *Rate `json:"rate,omitzero"`
	// A ceiling, all users together.
	Budget *Budget `json:"budget,omitzero"`
}

type AccessPolicyApproval struct {
	// The roles that may approve.
	By []string `json:"by,omitzero"`
	// Refused if nobody decides in this time. A Go duration: `30s`, `15m`, `168h`.
	Within string `json:"within,omitzero"`
}

type AccessPolicyLoop struct {
	// The roles that may start it.
	StartedBy []string `json:"startedBy,omitzero"`
}

type AccessPolicySpec struct {
	// For each operation `<tool>.<operation>`, the roles that may use it through any agent.
	Roles map[string][]string `json:"roles,omitzero"`
	// Rights several agents share, by a name of your choice. Agents name them; a set can't name another.
	Sets map[string]RightsSet `json:"sets,omitzero"`
	// For each Agent, by name, what it's granted and who may use it.
	Agents map[string]AgentGrant `json:"agents,omitzero"`
	// For each platform service (`eval-runner`, `loop-runner`, the knowledge base), what it's granted. What agents use while an Eval tests them counts against `eval-runner`'s budget, not theirs.
	Services map[string]ServiceGrant `json:"services,omitzero"`
	// Operations that need a person's approval, call by call, when nobody asked: in a Loop or a scheduled run. An `irreversible` operation that isn't listed is refused there.
	Approvals map[string]AccessPolicyApproval `json:"approvals,omitzero"`
	// For each Loop that people start, by name, who may.
	Loops map[string]AccessPolicyLoop `json:"loops,omitzero"`
}

type AccessPolicyStatusAgent struct {
	// Operations.
	Tools []string `json:"tools,omitzero"`
	// Models.
	Models []string `json:"models,omitzero"`
	// EgressProfiles, besides the Org's `defaultEgress`.
	Egress []string `json:"egress,omitzero"`
}

type AccessPolicyStatus struct {
	StatusHead `json:",inline"`
	// The hash of the version in force: at the gateways, and at a code sandbox reached directly.
	Hash string `json:"hash,omitzero"`
	// Each agent's rights in full, by its name.
	Agents map[string]AccessPolicyStatusAgent `json:"agents,omitzero"`
	// Irreversible operations in a set, which it doesn't grant: list them under the agents that need them.
	Withheld []string `json:"withheld,omitzero"`
	// Why `Enforceable` is false. Nothing is published then: the version before stays in force.
	Unenforceable []string `json:"unenforceable,omitzero"`
	// References to nothing: allowed, reported.
	Unknown []string `json:"unknown,omitzero"`
}

type AgentResources struct {
	// CPU.
	CPU any `json:"cpu,omitzero"`
	// Memory.
	Memory any `json:"memory,omitzero"`
}

type AgentNeeds struct {
	// Operations.
	Tools []string `json:"tools,omitzero"`
	// Models.
	Models []string `json:"models,omitzero"`
}

type Input struct {
	// Its type.
	Type string `json:"type,omitzero"`
	// What it is.
	Description *string `json:"description,omitzero"`
}

type AgentTask struct {
	// The folder holding the result.
	Result string `json:"result,omitzero"`
	// How long a finished run, its history included, is kept. A Go duration: `30s`, `15m`, `168h`.
	Retain string `json:"retain,omitzero"`
	// A run's time limit, all its attempts together; a run over it is stopped, and has failed. Waiting for an approval doesn't count. A Go duration: `30s`, `15m`, `168h`.
	Timeout string `json:"timeout,omitzero"`
	// How often a run that acts as the agent itself is tried, if its sandbox crashes. More than 1 only where repeating it is harmless: every operation in `needs` is `read`, and it has no egress of its own. A run a person started isn't tried again: their token went with the sandbox.
	Attempts int64 `json:"attempts,omitzero"`
	// What a run is given besides its goal, by name; all are required. From the person starting it, the webhook's JSON body, or the Loop's `input`.
	Input map[string]Input `json:"input,omitzero"`
}

type AgentSchedule struct {
	// A cron schedule, in UTC.
	Cron string `json:"cron,omitzero"`
	// Started by `agent-proxy`'s `/trigger/<org>/<agent>`.
	Webhook *bool `json:"webhook,omitzero"`
	// The run's goal.
	Goal string `json:"goal,omitzero"`
}

type AgentEval struct {
	// The Eval.
	Name string `json:"name,omitzero"`
	// The gate: a revision must pass it before it gets traffic. Otherwise it only reports.
	Blocks *bool `json:"blocks,omitzero"`
	// The pass rate it needs, in percent.
	MinPass int64 `json:"minPass,omitzero"`
	// Also run it against the revision serving, on this schedule, in UTC. Only reports.
	Cron string `json:"cron,omitzero"`
}

type AgentCardSkill struct {
	// Its name.
	Name string `json:"name"`
	// What it does.
	Description *string `json:"description,omitzero"`
}

type AgentCard struct {
	// What it does, for people.
	Description *string `json:"description,omitzero"`
	// Its skills.
	Skills []AgentCardSkill `json:"skills,omitzero"`
}

type AgentSpec struct {
	// How it runs.
	Archetype string `json:"archetype,omitzero"`
	// Its image, by digest. It meets the contract in docs/AGENT-GUIDE.md, whatever framework is inside.
	Image string `json:"image,omitzero"`
	// Where it listens in its sandbox.
	Port int64 `json:"port,omitzero"`
	// Its sandbox's limits.
	Resources *AgentResources `json:"resources,omitzero"`
	// `service`: sandboxes of the revision serving, sharing its requests; 1 if none.
	Replicas int64 `json:"replicas,omitzero"`
	// Given to the agent as `AGENT_SETTINGS` (JSON, at most 30 KiB). Free-form.
	Settings map[string]any `json:"settings,omitzero"`
	// What it needs. Checked against the AccessPolicy; grants nothing.
	Needs *AgentNeeds `json:"needs,omitzero"`
	// For a Model in `needs`, the one that answers when its provider fails. Both are in `needs`, so both must be granted. Only one step: the second has no fallback of its own in that call.
	Fallback map[string]string `json:"fallback,omitzero"`
	// EgressProfiles, for hosts besides the platform's own; the Org's `defaultEgress` if none. Any other must be granted in the AccessPolicy.
	Egress []string `json:"egress,omitzero"`
	// `session`: suspend a sandbox after this long without a message. Its files are stored then, so a crash loses those changed since. A Go duration: `30s`, `15m`, `168h`.
	Idle string `json:"idle,omitzero"`
	// `session`: delete a suspended sandbox, and the conversation's history, after this long. A Go duration: `30s`, `15m`, `168h`.
	Retain string `json:"retain,omitzero"`
	// `task`: a run's limits and its result.
	Task *AgentTask `json:"task,omitzero"`
	// `task`: what starts its runs, instead of a person. They act as the agent itself.
	Schedule *AgentSchedule `json:"schedule,omitzero"`
	// `service` and `session`: the Evals that test it.
	Evals []AgentEval `json:"evals,omitzero"`
	// `service` and `session`: its A2A card, which tells clients what it does.
	Card *AgentCard `json:"card,omitzero"`
}

type AgentStatusRevisionsCurrentReplacing struct {
	// Its name.
	Sandbox string `json:"sandbox,omitzero"`
	// Since when it must go (RFC 3339).
	Since string `json:"since,omitzero"`
}

type AgentStatusRevisionsCurrent struct {
	// Its number, counting from 1. A revision that returns keeps its number.
	Number *int64 `json:"number,omitzero"`
	// Its image.
	Image string `json:"image,omitzero"`
	// The hash of what makes it a revision: `image`, `settings`, `resources` and `port`. Equal hashes are the same revision. The number before the `-` says how it was made.
	Hash string `json:"hash,omitzero"`
	// The template its sandboxes are made from, and the start of their names. It changes without a new revision when the platform's part does, such as a gateway's address.
	Template string `json:"template,omitzero"`
	// Where it listens. `spec.port` can already be the next revision's.
	Port int64 `json:"port,omitzero"`
	// `service`: its sandboxes that have started and are ready. `agent-proxy` sends nothing to any other, and without a `port` nothing at all. A name leaves the list before its sandbox is stopped.
	Sandboxes []string `json:"sandboxes,omitzero"`
	// When it started serving (RFC 3339).
	Since string `json:"since,omitzero"`
	// It served before and came back, without passing its Evals again.
	Returned *bool `json:"returned,omitzero"`
	// Sandboxes that must go, since a host or a credential was taken away. A connection from before can still be open there. Also those of earlier revisions.
	Replacing []AgentStatusRevisionsCurrentReplacing `json:"replacing,omitzero"`
}

type AgentStatusRevisionsCandidate struct {
	// Its number, counting from 1. A revision that returns keeps its number.
	Number *int64 `json:"number,omitzero"`
	// Its image.
	Image string `json:"image,omitzero"`
	// The hash of what makes it a revision: `image`, `settings`, `resources` and `port`. Equal hashes are the same revision. The number before the `-` says how it was made.
	Hash string `json:"hash,omitzero"`
	// The template its sandboxes are made from, and the start of their names. It changes without a new revision when the platform's part does, such as a gateway's address.
	Template string `json:"template,omitzero"`
	// Where it listens. `spec.port` can already be the next revision's.
	Port int64 `json:"port,omitzero"`
	// `service`: its sandboxes that have started and are ready. `agent-proxy` sends nothing to any other, and without a `port` nothing at all. A name leaves the list before its sandbox is stopped.
	Sandboxes []string `json:"sandboxes,omitzero"`
	// The result of the Evals that block, together.
	Gate string `json:"gate,omitzero"`
}

type AgentStatusRevisionsHistory struct {
	// Its number, counting from 1. A revision that returns keeps its number.
	Number *int64 `json:"number,omitzero"`
	// Its image.
	Image string `json:"image,omitzero"`
	// The hash of what makes it a revision: `image`, `settings`, `resources` and `port`. Equal hashes are the same revision. The number before the `-` says how it was made.
	Hash string `json:"hash,omitzero"`
	// The template its sandboxes are made from, and the start of their names. It changes without a new revision when the platform's part does, such as a gateway's address.
	Template string `json:"template,omitzero"`
	// What the Evals that block said.
	Gate string `json:"gate,omitzero"`
	// When it last started serving (RFC 3339). None if it never did.
	Since string `json:"since,omitzero"`
	// When it last stopped serving (RFC 3339).
	Until string `json:"until,omitzero"`
	// Its template and snapshot are kept, so it can return at once. The newest one that served is.
	Ready *bool `json:"ready,omitzero"`
}

type AgentStatusRevisions struct {
	// The revision serving.
	Current *AgentStatusRevisionsCurrent `json:"current,omitzero"`
	// A revision being released, or the newest one that didn't pass.
	Candidate *AgentStatusRevisionsCandidate `json:"candidate,omitzero"`
	// The last ten, newest first. One that passed and served can return without passing again.
	History []AgentStatusRevisionsHistory `json:"history,omitzero"`
}

type AgentStatusEval struct {
	// The Eval.
	Name string `json:"name,omitzero"`
	// The Agent's revision it tested.
	Revision *int64 `json:"revision,omitzero"`
	// The Eval's own revision: its ConfigMap's hash, or the specification's commit.
	Source string `json:"source,omitzero"`
	// Its result. `Errored` says something about the eval, not the agent, and never counts as a pass.
	State string `json:"state,omitzero"`
	// The pass rate, in percent.
	PassRate *float64 `json:"passRate,omitzero"`
	// What failed.
	Failed []string `json:"failed,omitzero"`
	// When (RFC 3339).
	FinishedAt string `json:"finishedAt,omitzero"`
}

type AgentStatusSandboxesLastCrash struct {
	// The sandbox's name.
	Sandbox string `json:"sandbox,omitzero"`
	// When (RFC 3339).
	At string `json:"at,omitzero"`
	// Why, as the sandboxes' driver says.
	Message string `json:"message,omitzero"`
	// What became of it. `Restored`: a session, from its last snapshot and its history. `Retried`: a run, from its start. `Failed`: a run with no attempt left.
	Outcome string `json:"outcome,omitzero"`
}

type AgentStatusSandboxes struct {
	// Running.
	Running *int64 `json:"running,omitzero"`
	// Suspended.
	Suspended *int64 `json:"suspended,omitzero"`
	// Crashed, and not dealt with yet.
	Crashed *int64 `json:"crashed,omitzero"`
	// The newest crash.
	LastCrash *AgentStatusSandboxesLastCrash `json:"lastCrash,omitzero"`
}

type AgentStatus struct {
	StatusHead `json:",inline"`
	// Where it's reached: `https://<agent-proxy's host>/<org>/<agent>`.
	Endpoint string `json:"endpoint,omitzero"`
	// Its client's id in the identity provider.
	IdentityClient string `json:"identityClient,omitzero"`
	// The audience, or scope, a client asks for in a token to call it. The identity provider's driver decides its form.
	Audience string `json:"audience,omitzero"`
	// Why `Granted` is false.
	MissingGrants []string `json:"missingGrants,omitzero"`
	// The Holds stopping it, its Org's included. `Ready` is false while there's one.
	HeldBy []string `json:"heldBy,omitzero"`
	// Its revisions.
	Revisions *AgentStatusRevisions `json:"revisions,omitzero"`
	// The newest result of each Eval.
	Evals []AgentStatusEval `json:"evals,omitzero"`
	// `session` and `task`: its sandboxes.
	Sandboxes *AgentStatusSandboxes `json:"sandboxes,omitzero"`
}

type EvalCases struct {
	// A ConfigMap in the Org's namespace, with `golden.yaml`, `redteam.yaml` or both.
	ConfigMap string `json:"configMap,omitzero"`
}

type EvalConversationsSpecification struct {
	// A folder in a git repository.
	Git Git `json:"git,omitzero"`
}

type EvalConversationsModels struct {
	// Plays the people.
	Persona string `json:"persona,omitzero"`
	// Grades the conversations. Never a Model the tested Agent needs: a model is lenient with itself.
	Judge string `json:"judge,omitzero"`
}

type EvalConversations struct {
	// The framework's driver. An open name, not a list: `<name>`, or `<domain>/<name>` for one made elsewhere.
	Driver string `json:"driver,omitzero"`
	// The folder with the specification, in the framework's own format.
	Specification EvalConversationsSpecification `json:"specification,omitzero"`
	// The Models the framework itself uses, granted to the service `eval-runner`.
	Models EvalConversationsModels `json:"models,omitzero"`
	// Behaviours of which every graded run must pass, whatever the overall rate: that rate is an average, and hides a single failure.
	MustPass []string `json:"mustPass,omitzero"`
}

type EvalUser struct {
	// Its name in the identity provider, as a case's `user` or a persona's `metadata.user` gives it.
	Name string `json:"name,omitzero"`
	// Its role.
	Role string `json:"role,omitzero"`
	// Its password, in the controller's namespace. Its annotation `loopstrata.org/org` must name the Org.
	Credential SecretKey `json:"credential,omitzero"`
}

type EvalSpec struct {
	// What it tests.
	Description string `json:"description,omitzero"`
	// Single questions, each with facts the answer must or must not contain. Checked by code, without a model.
	Cases *EvalCases `json:"cases,omitzero"`
	// Conversations of several turns with simulated people, graded from their traces by an eval framework.
	Conversations *EvalConversations `json:"conversations,omitzero"`
	// Who asks. Tools really run, so these users must own only test data.
	Users []EvalUser `json:"users,omitzero"`
	// A run's time limit; a run over it is `Errored`. A Go duration: `30s`, `15m`, `168h`.
	Timeout string `json:"timeout,omitzero"`
	// How long a run's report is kept. A Go duration: `30s`, `15m`, `168h`.
	Retain string `json:"retain,omitzero"`
}

type EvalStatus struct {
	StatusHead `json:",inline"`
	// Its revision: the ConfigMap's hash, or the specification's commit.
	Source string `json:"source,omitzero"`
	// How many Agents list it.
	UsedBy *int64 `json:"usedBy,omitzero"`
}

type LoopTarget struct {
	// Its name.
	Name string `json:"name,omitzero"`
	// The operation that measures it, with no arguments: `<tool>.<operation>`, with effect `read`, on a Tool that acts as the agent. Called as the service `loop-runner`.
	Operation string `json:"operation,omitzero"`
	// The number in its result, as a dotted path.
	Field string `json:"field,omitzero"`
	// Met at this or more.
	Min *float64 `json:"min,omitzero"`
	// Met at this or less.
	Max *float64 `json:"max,omitzero"`
}

type LoopTrigger struct {
	// A cron schedule, in UTC.
	Cron string `json:"cron,omitzero"`
	// Started by `agent-proxy`'s `/trigger/<org>/loops/<loop>`; its JSON body is the input.
	Webhook *bool `json:"webhook,omitzero"`
	// Started by a person the AccessPolicy's `loops` allows. The run still acts as the agents, not as them.
	Person *bool `json:"person,omitzero"`
}

type LoopStage struct {
	// Its name.
	Name string `json:"name,omitzero"`
	// A `task` Agent of the Org, without a `schedule`. It gets the goal, the inputs it declares and the results of the stages before it.
	Agent string `json:"agent,omitzero"`
	// This stage's part of the goal.
	Goal string `json:"goal,omitzero"`
	// Wait for a person to accept its result before going on.
	Pause *bool `json:"pause,omitzero"`
}

type LoopBudget struct {
	// Passes through the stages.
	Iterations int64 `json:"iterations,omitzero"`
	// Running time; waiting for a person doesn't count. A Go duration: `30s`, `15m`, `168h`.
	Time string `json:"time,omitzero"`
	// Model tokens, all stages together.
	ModelTokens int64 `json:"modelTokens,omitzero"`
}

type LoopEscalate struct {
	// The roles that may decide.
	To []string `json:"to,omitzero"`
	// The run is stopped if nobody decides in this time. A Go duration: `30s`, `15m`, `168h`.
	Within string `json:"within,omitzero"`
}

type LoopSpec struct {
	// What it's for, in words: given to every stage's agent.
	Goal string `json:"goal,omitzero"`
	// How the goal is measured, independently of the agents. All must be met; none means one pass through the stages is enough.
	Targets []LoopTarget `json:"targets,omitzero"`
	// What it acts on, as names the Org agrees on. Loops sharing one never run at the same time.
	Scope []string `json:"scope,omitzero"`
	// Which of the Loops waiting for the same scope goes first: the higher.
	Priority *int64 `json:"priority,omitzero"`
	// What starts a run: exactly one.
	Trigger LoopTrigger `json:"trigger,omitzero"`
	// What a run is given, by name; all are required.
	Input map[string]Input `json:"input,omitzero"`
	// The stages, in order.
	Stages []LoopStage `json:"stages,omitzero"`
	// What one run may spend. Out of budget with targets unmet, it asks a person.
	Budget *LoopBudget `json:"budget,omitzero"`
	// Who decides at a pause, when a stage fails, and when the budget is spent.
	Escalate LoopEscalate `json:"escalate,omitzero"`
	// Starts no run, and stops the current one before its next stage.
	Suspended *bool `json:"suspended,omitzero"`
}

type LoopStatusTarget struct {
	// Its name.
	Name string `json:"name,omitzero"`
	// The value.
	Value *float64 `json:"value,omitzero"`
	// Whether it's met.
	Met *bool `json:"met,omitzero"`
	// When (RFC 3339).
	MeasuredAt string `json:"measuredAt,omitzero"`
}

type LoopStatusLastRun struct {
	// Its id.
	ID string `json:"id,omitzero"`
	// Its state.
	State string `json:"state,omitzero"`
	// The stage it's at.
	Stage string `json:"stage,omitzero"`
	// The pass it's on, counting from 1.
	Iteration *int64 `json:"iteration,omitzero"`
	// When it started (RFC 3339).
	StartedAt string `json:"startedAt,omitzero"`
	// When it finished (RFC 3339).
	FinishedAt string `json:"finishedAt,omitzero"`
}

type LoopStatus struct {
	StatusHead `json:",inline"`
	// Why `AgentsReady` or `Granted` is false.
	Missing []string `json:"missing,omitzero"`
	// The Holds stopping it: its own, its Org's, or an Agent's in its stages. `Ready` is false while there's one.
	HeldBy []string `json:"heldBy,omitzero"`
	// The targets.
	Targets []LoopStatusTarget `json:"targets,omitzero"`
	// The newest run.
	LastRun *LoopStatusLastRun `json:"lastRun,omitzero"`
}

type HoldSpec struct {
	// The Agent to stop. It needn't exist yet.
	Agent string `json:"agent,omitzero"`
	// The Loop to stop.
	Loop string `json:"loop,omitzero"`
	// Stops every Agent, Loop and Eval of the Org.
	Org *bool `json:"org,omitzero"`
	// Why, for whoever finds it stopped.
	Reason string `json:"reason,omitzero"`
	// Who created it: their username in Kubernetes, which policies/holds.yaml checks.
	By string `json:"by,omitzero"`
	// When it ends by itself (RFC 3339, in UTC); the controller deletes it then. If none, when someone deletes it.
	Until string `json:"until,omitzero"`
}

type HoldStatus struct {
	StatusHead `json:",inline"`
	// When `agent-proxy` began refusing (RFC 3339).
	Since string `json:"since,omitzero"`
	// Sandboxes it suspended or stopped.
	Sandboxes *int64 `json:"sandboxes,omitzero"`
}
