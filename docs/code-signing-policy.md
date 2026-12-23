# Code signing policy

Free code signing provided by [SignPath.io](https://about.signpath.io/), certificate by [SignPath Foundation](https://signpath.org/).

> [!IMPORTANT]
> **Current status:** SignPath Foundation accepted Gentle AI into its open-source program, but the production certificate has not been issued yet. Official Windows binaries stay suspended until they can be signed, so Windows installs from source. The rules below apply to every release signed with that certificate.

## What gets signed

Only the Windows executables (`gentle-ai.exe`, `amd64` and `arm64`) that this project builds from this repository on GitHub Actions. Third-party binaries are never signed as Gentle AI, and binaries you build yourself, including with `go install`, are not signed.

The certificate is issued to SignPath Foundation, so Windows shows **SignPath Foundation** as the publisher.

## Team roles

| Role | Members |
| --- | --- |
| Committers and reviewers | [@Alan-TheGentleman](https://github.com/Alan-TheGentleman), [@decode2](https://github.com/decode2), [@egdev6](https://github.com/egdev6), [@ElCaaarnal](https://github.com/ElCaaarnal), [@dnlrsls](https://github.com/dnlrsls), [@barbatdev](https://github.com/barbatdev) |
| Approvers | [@Alan-TheGentleman](https://github.com/Alan-TheGentleman) |

- Changes proposed by anyone outside the team are reviewed by a team member before they are merged.
- An approver manually approves every production signing request.
- Team members must use multi-factor authentication on GitHub and, if they have an account there, on SignPath.

Authenticode signing is separate from the Minisign signature on `checksums.txt`; see [Release signing](release-signing.md) for that one.

## Privacy policy

See [Privacy](privacy.md) for what Gentle AI sends over the network, including its anonymous telemetry, and how to turn it off.

## Report a problem

If a signed file looks suspicious or breaks this policy, open an [issue](https://github.com/Gentleman-Programming/gentle-ai/issues) or write to SignPath at support@signpath.io.
