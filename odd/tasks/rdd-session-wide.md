# Codex session-wide RDD consent
Branch feat/codex-rdd-session-wide from e4df76ec4; one PR (estimate 150 lines), Go tests. Engram mirror pending registration.
## Specs
S1 "Dale, mejorá Gentle AI para que el consentimiento RDD sea por sesión, sin depender del worktree, incluso si arranco desde Codex fuera de un repo y trabajo en varios."
S2 "Mantené las revisiones activas y avanzá de forma autónoma hasta el merge."
## Tasks
T1 S1-S2 inline (single behavior), implemented: hook, compatibility, CLI tests, docs. Risk: item 2 (review permission).
T2 S2 inline, in progress: review, issue, PR, checks and merge under repository policy.
## Log
L1 Dale, mejorá Gentle AI para que el consentimiento RDD sea por sesión, sin depender del worktree, incluso si arranco desde Codex fuera de un repo y trabajo en varios. Mantené las revisiones activas y avanzá de forma autónoma hasta el merge.
L2 Keep consent separate from delivery, repository policy, frozen review bindings and pending questions.
L3 RED on e4df76ec4: TestCodexSessionConsentAcrossRepositories failed with "not a git repository"; GREEN: go test ./internal/cli -run '^TestCodexSession' -count=1 passed. Prototype prepared before issue approval.
L4 Dale, autorizo agregar status:approved y retirar status:needs-review del #6622. Seguí de forma autónoma hasta el merge con gh api como decode2, verificando que la CI esté en verde y CodeRabbit haya revisado el último SHA.
L5 Confirmed #6622 approved. Delivery requires CI and CodeRabbit on the final SHA.
L6 Independent isolated verification passed; retained decline and clone/global OFF probes. Differential hook check against e4df76ec4: only scope notice and grant changed.
L7 Windows suite incomplete (21 failing packages including CLI timeout). Fixed the new refusal guidance regression; six focused tests pass. Formatting and driven j111 pass. Windows benchmark cleanup errors also seen on base.
