from ..base import API_KEY, describe

# spin-code-sandbox, on Akamai Functions. `longest` is a run's longest time limit.
# As designed. `direct` needs its front component to check tokens and grants, which isn't built: COMPATIBILITY.md.
DRIVER = describe("Akamai Agent Sandbox, on Akamai Functions", "Short calculations in WebAssembly, at the edge.", features=["code-sessions", "direct"], keys=API_KEY,
                  languages=["python", "typescript"], longest="30s")
