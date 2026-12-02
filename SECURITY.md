# Security Policy

## Security Principles

Praxis is designed around explicit, fail-closed security boundaries:

1. **Financial fail-closed:** Praxis never activates paid API keys (`GEMINI_API_KEY`, `OPENAI_API_KEY`, ADC/Vertex AI) as automatic fallbacks and never bypasses provider quota limits. Real inference requires explicit single-run human authorization bound to an `execution_fingerprint`.
2. **Credential isolation:** Host credentials, SSH keys, personal `$HOME` directories, and OAuth session files must never be mounted into agent containers or committed to Git. Diagnostic outputs redact Bearer tokens, OAuth tokens, API keys, and cookies.
3. **No unrestricted execution flags:** Flags that disable safety barriers (such as `--dangerously-skip-permissions`) are strictly prohibited.
4. **Workspace & supervisor boundaries:** Agents run inside rootless Podman containers on disposable exported workspaces without `.git` metadata. `SelfGuard` prevents silent modifications to supervisor policies, validators, and security components.
5. **Mandatory human approval:** Independent validation produces signed evidence manifests, but promotion into any target repository always requires explicit human authorization.

## Known Residual Risks

- Server-side billing confirmation is not externally observable through current CLI output (`confirmed_externally: "unknown"`).
- Rootless Podman networking (`pasta`) isolates host loopback but does not enforce domain-level egress filtering yet.
- Container confinement shares the host Linux kernel (inherent to rootless containers).

## Reporting a Vulnerability

If you discover a security issue in Praxis:

- Do **not** open a public issue containing exploit details, credentials, or sensitive logs.
- Report the issue privately to the repository maintainer via GitHub Security Advisories (once enabled on the repository) or direct private contact with the owner.
- Include reproduction steps, affected files/commits, and potential impact.
