<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# The vendor map

The products that work in each part of Loopstrata's design. **It's a map of the field, not a list of what Loopstrata supports:** no driver is
built for any of them, but for a part of Keycloak's. [DRIVERS.md](DRIVERS.md) says how another product plugs in.

Products that the design is already written against, such as Casdoor and RAGFlow, are left off, except METIS and Keycloak. Some on the map could use a
driver that's already described, because they speak the same protocol: `s3`, `postgresql`, `openai-compatible` and `otlp`.
Of these, only `openai-compatible` is begun: it says [whether the service answers](CONTROLLER.md#model).

Most products were read about in their own docs or code on 13 and 14 Dec 2026. An asterisk (\*) means the fit wasn't checked, and comes
from general knowledge. Only Keycloak was run.

[![The vendor map. The tables below hold the same products, with links](vendor-map.png)](vendor-map.png)

## The four layers

### Loops

The business process: its goal, its stages, and where people decide.

| | Platforms | Open source | Independent |
|---|---|---|---|
| **Workflows** | [AWS Step Functions](https://docs.aws.amazon.com/step-functions/latest/dg/welcome.html), [Azure Durable Functions](https://learn.microsoft.com/en-us/azure/durable-task/durable-functions/durable-functions-overview), [Google Cloud Workflows](https://docs.cloud.google.com/workflows/docs/overview), [Cloudflare Workflows](https://developers.cloudflare.com/workflows/), [Vercel Workflows](https://vercel.com/docs/workflows), [LangChain LangGraph](https://docs.langchain.com/oss/python/langgraph/interrupts) | [Temporal](https://docs.temporal.io/), [Argo Workflows](https://argo-workflows.readthedocs.io/en/latest/) (orchestrates jobs), [Dapr Workflow](https://docs.dapr.io/developing-applications/building-blocks/workflow/workflow-overview/), [Conductor](https://github.com/conductor-oss/conductor), [Hatchet](https://github.com/hatchet-dev/hatchet), [DBOS](https://github.com/dbos-inc/dbos-transact-py), [Kestra](https://github.com/kestra-io/kestra) | [Temporal Cloud](https://temporal.io/cloud), [Inngest](https://www.inngest.com/docs), [Camunda](https://camunda.com/), [Restate](https://docs.restate.dev/) (source available), [n8n](https://github.com/n8n-io/n8n) (fair-code) |

### Agents

What does the work, whatever its framework.

| | Platforms | Open source | Independent |
|---|---|---|---|
| **Frameworks** | [AWS Strands Agents](https://strandsagents.com/), [Azure Agent Framework](https://learn.microsoft.com/en-us/agent-framework/overview/), [Google Cloud Agent Development Kit](https://adk.dev/), [Cloudflare Agents SDK](https://developers.cloudflare.com/agents/), [Vercel eve](https://vercel.com/eve) (built on its AI SDK), [LangChain LangGraph](https://docs.langchain.com/oss/python/langgraph/overview) | [Dapr Agents](https://github.com/dapr/dapr-agents), [CrewAI](https://docs.crewai.com/), [Pydantic AI](https://pydantic.dev/docs/ai/overview/), [AG2](https://github.com/ag2ai/ag2) (was AutoGen), [Agno](https://github.com/agno-agi/agno), [OpenAI Agents SDK](https://openai.github.io/openai-agents-python/), [Claude Agent SDK](https://github.com/anthropics/claude-agent-sdk-python), [Mastra](https://mastra.ai/) (open core), [LlamaIndex](https://github.com/run-llama/llama_index) | None: all of these are open source |

### Rights and gateways

Who may do what, checked on every call to a model or tool.

| | Platforms | Open source | Independent |
|---|---|---|---|
| **Gateways** | [AWS AgentCore Gateway](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway.html), [Azure AI Gateway](https://learn.microsoft.com/en-us/azure/ai-gateway/overview) (was part of API Management), [Google Cloud Agent Gateway](https://docs.cloud.google.com/gemini-enterprise-agent-platform/govern/gateways/agent-gateway-overview), [Cloudflare AI Gateway, MCP portals](https://developers.cloudflare.com/ai-gateway/), [Vercel AI Gateway](https://vercel.com/docs/ai-gateway) (models only), [LangChain LLM and Tool Gateway](https://docs.langchain.com/langsmith/llm-gateway) (beta) | [agentgateway](https://agentgateway.dev/), [Agent Router](https://theagentrouter.ai/) (was Envoy AI Gateway), [LiteLLM](https://docs.litellm.ai/docs/simple_proxy)\* (open core), [Higress](https://github.com/higress-group/higress)\* | [Kong](https://developer.konghq.com/ai-gateway/), [Prisma AIRS AI Gateway](https://portkey.ai/docs) (was Portkey; now Palo Alto Networks’), [TrueFoundry](https://www.truefoundry.com/docs) |
| **Model services** | [Amazon Bedrock](https://aws.amazon.com/bedrock/), [Microsoft Foundry](https://learn.microsoft.com/en-us/azure/foundry/what-is-foundry), [Google Cloud Gemini platform](https://docs.cloud.google.com/gemini/platform/models) (was Vertex AI), [Cloudflare Workers AI](https://developers.cloudflare.com/workers-ai/), [Vercel AI Gateway models](https://vercel.com/ai-gateway/models) | [vLLM](https://github.com/vllm-project/vllm)\*, [SGLang](https://github.com/sgl-project/sglang)\*, [Ollama](https://ollama.com/)\*, [KServe](https://kserve.github.io/website/)\* | [OpenAI](https://platform.openai.com/docs/overview)\*, [Mistral AI](https://docs.mistral.ai/)\*, [OpenRouter](https://openrouter.ai/docs/quickstart) |

### Isolated sandboxes

Where agents and generated code run, and the network rules around them.

| | Platforms | Open source | Independent |
|---|---|---|---|
| **Sandboxes** | [AWS AgentCore Runtime](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/agents-tools-runtime.html), [Azure Foundry hosted agents](https://learn.microsoft.com/en-us/azure/foundry/agents/concepts/hosted-agents), [Google Cloud Agent Runtime](https://docs.cloud.google.com/gemini/platform/build/runtime), [Cloudflare Sandboxes](https://developers.cloudflare.com/sandbox/), [Vercel Sandbox](https://vercel.com/docs/sandbox/concepts/firewall), [LangChain LangSmith Sandboxes](https://docs.langchain.com/langsmith/sandbox-auth-proxy) | [OpenSandbox](https://open-sandbox.ai), [E2B Runtime](https://github.com/e2b-dev/runtime), [Agent Sandbox](https://agent-sandbox.sigs.k8s.io/), [OpenKruise Agents](https://github.com/openkruise/agents) | [E2B Cloud](https://docs.e2b.dev/), [Daytona](https://www.daytona.io/docs/en/network-limits/), [Blaxel](https://docs.blaxel.ai/) |
| **Code** | [AWS Code Interpreter](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/code-interpreter-tool.html), [Azure Container Apps sessions](https://learn.microsoft.com/en-us/azure/container-apps/sessions-code-interpreter), [Google Cloud Code Execution](https://docs.cloud.google.com/gemini/platform/scale/sandbox/code-execution-overview), [Cloudflare Dynamic Workers](https://developers.cloudflare.com/dynamic-workers/), [Vercel Sandbox](https://vercel.com/docs/sandbox), [LangChain LangSmith Sandboxes](https://docs.langchain.com/langsmith/sandboxes) | [E2B Runtime](https://github.com/e2b-dev/runtime), [OpenSandbox](https://github.com/opensandbox-group/OpenSandbox), [microsandbox](https://github.com/superradcompany/microsandbox)\* | [E2B Cloud](https://docs.e2b.dev/), [Modal](https://modal.com/docs/guide/sandbox-networking), [Runloop](https://docs.runloop.ai/) |

## The three planes across them

These aren't layers: each runs through all four.

### Identity

Who is acting: the signed-in user, or the agent itself, known in every layer.

| | Platforms | Open source | Independent |
|---|---|---|---|
| **Identity** | [AWS AgentCore Identity](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/on-behalf-of-token-exchange.html), [Azure Entra Agent ID](https://learn.microsoft.com/en-us/entra/agent-id/agent-on-behalf-of-oauth-flow), [Google Cloud Agent Identity](https://docs.cloud.google.com/gemini-enterprise-agent-platform/govern/agent-identity-overview), [Cloudflare Access](https://developers.cloudflare.com/cloudflare-one/access-controls/)\* (needs your own provider), [Vercel Passport](https://vercel.com/docs/passport) (needs your own provider; Enterprise plan) | [Keycloak](https://www.keycloak.org/securing-apps/token-exchange), [Zitadel](https://zitadel.com/docs/guides/integrate/token-exchange), [authentik](https://goauthentik.io/) (open core) | [Okta](https://developer.okta.com/docs/guides/set-up-token-exchange/main/)\*, [Auth0](https://auth0.com/blog/the-many-faces-of-oauth2-token-exchange/)\*, [Ping Identity](https://www.pingidentity.com/)\* |

### Data

What is kept: documents, memories, conversations and runs.

| | Platforms | Open source | Independent |
|---|---|---|---|
| **Knowledge** | [AWS Bedrock Knowledge Bases](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway-target-connector-managed-kb.html) (the managed kind), [Azure Foundry IQ](https://learn.microsoft.com/en-us/azure/foundry/agents/concepts/what-is-foundry-iq), [Google Cloud Agent Search](https://docs.cloud.google.com/generative-ai-app-builder/docs/introduction) (was Vertex AI Search), [Cloudflare AI Search](https://developers.cloudflare.com/ai-search/), [LangChain Retrievers](https://docs.langchain.com/oss/python/deepagents/retrieval) (a library) | [Onyx](https://docs.onyx.app/deployment/configuration/mcp_server) (open core), [OpenSearch](https://opensearch.org/)\*, [Weaviate](https://weaviate.io/)\* (open core), [Qdrant](https://qdrant.tech/)\* | [Pinecone](https://docs.pinecone.io/guides/agents/mcp-server), [Elastic](https://www.elastic.co/elasticsearch), [Vectara](https://docs.vectara.com/docs/) |
| **Memory** | [AWS AgentCore Memory](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/memory.html), [Azure Foundry memory](https://learn.microsoft.com/en-us/azure/foundry/agents/concepts/what-is-memory) (preview), [Google Cloud Memory Bank](https://docs.cloud.google.com/gemini/platform/scale/memory-bank), [Cloudflare Agent Memory](https://developers.cloudflare.com/agent-memory/) (private beta), [LangChain LangGraph stores](https://docs.langchain.com/oss/python/langgraph/stores) | [Mem0](https://github.com/mem0ai/mem0), [Hindsight](https://github.com/hindsightai/hindsight), [Graphiti](https://github.com/getzep/graphiti), [Letta Code](https://github.com/letta-ai/letta-code)\* (Letta’s server is retired) | [Zep](https://help.getzep.com/), [Mem0 Platform](https://docs.mem0.ai/platform/overview), [Supermemory](https://supermemory.ai/docs/intro) |
| **History** | [Amazon S3](https://aws.amazon.com/s3/)\*, [Azure Blob Storage](https://learn.microsoft.com/en-us/azure/storage/blobs/storage-blobs-introduction)\* (not S3’s API), [Google Cloud Storage](https://docs.cloud.google.com/storage/docs/introduction)\*, [Cloudflare R2](https://developers.cloudflare.com/r2/), [Vercel Blob](https://vercel.com/docs/vercel-blob)\* (not S3’s API), [LangChain Checkpointers](https://docs.langchain.com/oss/python/langgraph/checkpointers) (LangGraph only) | [SeaweedFS](https://github.com/seaweedfs/seaweedfs), [RustFS](https://rustfs.com/)\*, [Ceph](https://ceph.io/en/)\* | [Backblaze B2](https://www.backblaze.com/cloud-storage)\*, [Wasabi](https://wasabi.com/)\* |
| **State** | [Amazon RDS](https://aws.amazon.com/rds/postgresql/)\*, [Azure Database for PostgreSQL](https://learn.microsoft.com/en-us/azure/postgresql/overview)\*, [Google Cloud SQL](https://docs.cloud.google.com/sql/docs/postgres)\*, [Cloudflare D1, Durable Objects](https://developers.cloudflare.com/d1/) (not PostgreSQL), [Vercel Marketplace storage](https://vercel.com/docs/storage)\* (from partners) | [CloudNativePG](https://cloudnative-pg.io/)\*, [Crunchy operator](https://github.com/CrunchyData/postgres-operator)\*, [Zalando operator](https://github.com/zalando/postgres-operator)\* | [Neon](https://neon.com/docs), [Supabase](https://supabase.com/docs) |

### Observation

What agents did, and how well they did it.

| | Platforms | Open source | Independent |
|---|---|---|---|
| **Traces** | [AWS AgentCore Observability](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/observability.html), [Azure Foundry observability](https://learn.microsoft.com/en-us/azure/foundry/concepts/observability), [Google Cloud Agent traces](https://docs.cloud.google.com/gemini/platform/optimize/observability/traces), [Cloudflare Agent tracing](https://developers.cloudflare.com/agents/runtime/observability/tracing/) (on Workers traces), [Vercel Agent Runs](https://vercel.com/docs/agent-runs) (beta, eve only), [LangChain LangSmith](https://docs.langchain.com/langsmith/trace-with-opentelemetry) | [Opik](https://github.com/comet-ml/opik), [MLflow](https://mlflow.org/)\*, [SigNoz](https://signoz.io/)\* (open core), [Jaeger](https://www.jaegertracing.io/)\* | [Datadog](https://docs.datadoghq.com/llm_observability/instrument/otel_instrumentation/), [Arize AX](https://docs.arize.com/ax), [Braintrust](https://www.braintrust.dev/docs) |
| **Evals** | [AWS AgentCore Evaluations](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/user-simulation.html), [Azure Foundry evaluations](https://learn.microsoft.com/en-us/azure/foundry/how-to/evaluate-generative-ai-app), [Google Cloud Simulated evaluation](https://docs.cloud.google.com/gemini/platform/optimize/evaluation/evaluate-simulated), [LangChain LangSmith simulation](https://docs.langchain.com/langsmith/multi-turn-simulation) | [LangWatch Scenario](https://github.com/langwatch/scenario), [DeepEval](https://deepeval.com/), [promptfoo](https://www.promptfoo.dev/docs/providers/simulated-user/), [MLflow](https://mlflow.org/docs/latest/genai/eval-monitor/running-evaluation/conversation-simulation/) | [Braintrust](https://www.braintrust.dev/docs/evaluate)\*, [Arize AX](https://docs.arize.com/ax)\* |

Eval tools from governments, or for regulation: [METIS](https://github.com/govtech-responsibleai/metis) (Singapore), [Kaleidoscope](https://github.com/govtech-responsibleai/kaleidoscope) (Singapore), [AI Verify Evals Toolkit](https://github.com/aiverify-foundation/aiverify-evals-toolkit) (Singapore), [Inspect](https://inspect.aisi.org.uk/) (United Kingdom), [Dioptra](https://github.com/usnistgov/dioptra) (United States), [aisev](https://github.com/Japan-AISI/aisev) (Japan), [COMPL-AI](https://compl-ai.org/) (for the EU AI Act).

## Around the platform

Added after the picture was made, so **these aren't in it**. [ARCHITECTURE.md](ARCHITECTURE.md#protecting-whats-exposed) says where each would stand. Content checks work at the gateways or beside them,
and edge protection in front of `agent-proxy`. Neither is a part that a driver fills today, except what the gateway's own driver sets.

| | Platforms | Open source | Independent |
|---|---|---|---|
| **Content checks** (prompt injection, harmful text, personal data) | [AWS Bedrock Guardrails](https://docs.aws.amazon.com/bedrock/latest/userguide/guardrails-sensitive-filters.html), [Azure AI Content Safety](https://learn.microsoft.com/en-us/azure/ai-services/content-safety/overview), [Google Cloud Model Armor](https://docs.cloud.google.com/model-armor/overview), [Cloudflare AI Security for Apps](https://developers.cloudflare.com/waf/detections/ai-security-for-apps/) (was Firewall for AI), [LangChain guardrails](https://docs.langchain.com/oss/python/langchain/guardrails) (a library) | [Presidio](https://github.com/data-privacy-stack/presidio)\* (personal data only), [NeMo Guardrails](https://github.com/NVIDIA-NeMo/Guardrails), [agentgateway](https://github.com/agentgateway/agentgateway) (in the gateway) | [Check Point AI Guardrails](https://docs.lakera.ai/docs/defenses) (was Lakera) |
| **Edge protection** (bots, floods, web attacks) | [AWS WAF Bot Control](https://docs.aws.amazon.com/waf/latest/developerguide/waf-bot-control.html), [Azure Front Door bot protection](https://learn.microsoft.com/en-us/azure/web-application-firewall/afds/waf-front-door-policy-configure-bot-protection), [Google Cloud Armor](https://docs.cloud.google.com/armor/docs/bot-management), [Cloudflare Bots](https://developers.cloudflare.com/bots/), [Vercel BotID](https://vercel.com/docs/botid) (for apps on Vercel) | [CrowdSec](https://github.com/crowdsecurity/crowdsec), [Coraza](https://github.com/corazawaf/coraza) (a web application firewall, with the OWASP rules) | [Akamai Bot Manager](https://www.akamai.com/products/bot-manager), [DataDome](https://docs.datadome.co/docs/welcome-to-datadome-platform)\*, [HUMAN](https://www.humansecurity.com/)\* |

## Notes

- **Content checks:** Akamai Firewall for AI is left off, as it's part of the gateway the design is written against. Bedrock Guardrails doesn't mask personal data in the arguments of tool calls.
- **Edge protection:** Cloudflare and AWS describe [Web Bot Auth](https://developers.cloudflare.com/bots/reference/bot-verification/web-bot-auth/), by which an agent signs its requests. That's a better way to know another agent than a
  bot score.

- **Workflows are for comparison.** Loopstrata is designed to run Loops itself, so none of these plugs in as a provider. Agents can use any framework.
- **Among the government and regulation tools,** only METIS and Inspect are built to test agents. Kaleidoscope scores the answers of any AI app.
  The others test models and apps. COMPL-AI isn't a government's: ETH Zurich, INSAIT and LatticeFlow AI made it, for the EU AI Act.
- **History and State** show each cloud's general storage, which is what a driver would use.
- **[WeKnora](https://github.com/Tencent/WeKnora)** (Knowledge, open source) was read after the picture was made, so it's in neither the picture nor the table.
  [DRIVERS.md](DRIVERS.md#what-a-knowledge-base-leaves-to-its-driver) compares it with RAGFlow.
- Names and logos belong to their owners. Being listed here, or not, isn't an endorsement either way.
