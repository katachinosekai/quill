# Quill 0.1.36

- Answer standalone numbered questions on Desktop and paired Android. Quill preserves authored reply labels and question rationale and sends the selected answers together.

# Quill 0.1.35

- **Direct local** is the only backend for new local sessions. It connects to a compatible Messages endpoint with Plan mode, scoped file tools, per-call approvals, and explicitly configured MCP tools.
- An eligible legacy local topic can move to a fresh Direct local session from its tab backend menu. Review or clear the checkpoint draft, then approve the move. Quill keeps the original transcript and waits for the old session to become idle.
- Paired devices can control Direct local sessions through the global and per-device grants. Switch a device to read-only while keeping it paired.
- Use Session inspector to set a tab-specific skill, block named tools, or run a one-shot text helper on the tab's configured model.
- After a verified guardrail stop, Quill can prepare a local recovery draft from the last confirmed successful turn and include eligible earlier kmem state. Uncertain cutoffs prompt manual review.
- On Linux, preview an exact artifact bundle and approve one isolated ChatGPT review from the session inspector. This uses a separately signed-in Codex profile and requires Bubblewrap, pasta, and nftables.
- Native Bash in Direct local requires a command-bound kmem guard grant. Claude plugin packages, executable hooks, and persistent subagents remain Claude Code features.

# Quill 0.1.34

- Restore the selected Quill and kmem operator conversations when Desktop opens. Route paired approvals and messages to the conversation they came from.
- Verify handoffs on restart, clear, and end for Codex sessions attached to kmem with `end-check` and `handoff-checkpoint` support. Once an ending session starts stopping, it blocks new messages. Staged guard checks require all three hooks to be ready and kmem to report evidence for that session.
- kmem migration backups retain the directory structure of linked notes. Undo restores migration hook changes while preserving later settings edits.
- Open the session inspector for provider context, permissions, and read-only MCP status. Use Git review to compare files and add selected feedback to the owning session’s draft.

# Quill 0.1.33

- Quill reopens the topic tabs that were open when it last ran, in the same order and with the previous tab selected. On a fresh launch, topic tabs start new coordinator sessions with their saved settings.
- If a topic cannot start, its tab stays open so you can retry. Quill avoids starting a duplicate coordinator for a topic already open in another session.

# Quill 0.1.32

- The tab-bar plus opens a new tab like Ctrl+T.
- New Topic offers ChatGPT, Claude Code, and Local with the current default selected.
- New topics reopen with the backend, model, permissions, and preset chosen during setup.

# Quill 0.1.31

- Choose the model and permission mode when creating a topic, then use defaults or a saved preset for that model.
- Save and launch local model server presets from Settings. Quill shares a compatible local server between sessions and closes it when no session needs it.

# Quill 0.1.30 release candidate

- Messages to named sessions appear in the recipient’s inbox on arrival. Quill submits them at idle and shows a receipt.
- The worker strip shows subagents and background jobs for the active session. Codex worker activity stays visible across parent turns.
- The optional kmem panel opens to the assistant, with tasks, memory and other utilities in the sidebar.
- The kmem panel shows whether Codex can run the configured kmem guard and startup hooks. Review changed or untrusted hooks in Codex with `/hooks`.
- Quill looks up guard evidence using the active Codex thread. With a compatible staged kmem, it can verify an idle staged session using one read-only probe per thread and rollout round.
- Existing kmem installations require a signed release and an independently provisioned trust key. Per-session rollout evidence requires kmem's `rollout-session-guard` capability and its matching launcher.

# Quill 0.1.29

- Codex uses the installed CLI and its existing sign-in. The model's reasoning effort is an inline slider.
- Codex uses Claude-style plan bars and a compact This session token summary.
- Plan card borders fit their content. Longer text wraps at the available width.
- Portrait keeps Settings, Quill, and kmem in the sidebar and lets you expand sessions to see their subagents.
- The Quill operator follows the latest message and offers a jump arrow after manual scrolling.
- Quill and kmem approval alerts clear when the request is answered or superseded.

## Verification

- Linux Wayland and native Windows focused checks cover the composer, usage, plan cards, subagents, operator scroll, and approval state.
- The Linux home-network unlock flow passed.
- Windows tests use the native test runner without a visible window. Use the installed build to spot-check layout with your display scale and provider sign-in after the update.
- Shared memory remains available through a separately installed compatible kmem.
