# Security policy

## Reporting a vulnerability

**Do not open a public issue for a security problem.** Use GitHub's [private
vulnerability reporting](https://github.com/vortilis/vorpilot/security/advisories/new),
or email **support@vortilis.com** with `security` in the subject.

Include what you did, what happened, your VorPilot version (Settings → About
in the Desktop app, the image tag on Server) and your operating system or
Kubernetes version. A proof of concept helps.

We will confirm we received your report and tell you what we decide to do
about it. We do not promise a response time — better to say so than to publish
a number we cannot keep. There is no bug bounty.

## Supported versions

Fixes ship in the next release and are not backported. The Desktop app updates
itself; Server CE is upgraded with its chart.

## Scope

In scope: the code in this repository — the Desktop app, Scout, Server CE and
its Helm chart — and the release artefacts built from it.

Out of scope: denial of service, load testing, scanner output with no
demonstrated impact, missing headers with nothing behind them, and anything
needing a machine or cluster you do not control.

## Verifying a release

Server CE images and the `vpce` chart in the OCI registry are signed with
keyless cosign by this repository's release workflow, and the images also
carry a GitHub build attestation. Each Desktop release ships a signed
`checksums.txt`. An artefact that does not verify is itself worth reporting.
