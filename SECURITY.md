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
its Helm chart — and the release artifacts built from it. Reports about
[VorPilot Server](https://github.com/vortilis/se/blob/main/SECURITY.md) and
[vorpf](https://github.com/vortilis/vorpf) are taken here too.

Out of scope: denial of service, load testing, scanner output with no
demonstrated impact, missing headers with nothing behind them, and anything
needing a machine or cluster you do not control.

## Verifying a release

Server CE images and the `vpce` chart in the OCI registry are signed with
keyless cosign by this repository's release workflow, and the images also
carry a GitHub build attestation.

Each Desktop release ships a `checksums.txt` and its Ed25519 signature,
`checksums.txt.385ce08b.sig` — `385ce08b` is the key's id, the first 8 hex
digits of SHA-256 over the raw 32-byte key, a different hash from the
fingerprint below. The public key is
[`desktop/backend/updater/keys/release.pub.pem`](desktop/backend/updater/keys/release.pub.pem):
the app is built with it and checks every update against it, and the download
page on vortilis.com hands out the same key. Its SHA-256 fingerprint:

    adefa289426214645cd421332488cb0027125f513d20671421977c2b52344031

To check a key you downloaded, then a release with it (OpenSSL 3):

    openssl pkey -pubin -in release.pub.pem -outform DER | openssl dgst -sha256
    openssl pkeyutl -verify -pubin -inkey release.pub.pem \
      -rawin -in checksums.txt -sigfile checksums.txt.385ce08b.sig
    shasum -a 256 -c checksums.txt --ignore-missing

An artifact that does not verify is itself worth reporting.
