# Skill bench

`scripts/skill-bench.py` (PLAN 4.5.3) runs against a test site (PLAN 10.5). The pieces here:

- `bench.py arm` is the `--arm-command`: it sets `skills_hidden` in CT 100's `config.json`, restarts the control plane, and recreates the case's machines.
- `bench.py oracle` serves the admin paths the cases check (`/admin/machines/<name>/ssh-check` and `/ports`) on `127.0.0.1:8790`.
- `agent.sh` is the `--agent-cmd`: it runs each agent in the bench container, on the Proxmox host `BENCH_PVE`, container `BENCH_CT`.

The agents never run on an operator's machine. They run with `bypassPermissions`, and on macOS `ssh` reads the account's real home, not `$HOME`: an early run added the operator's public keys to a test machine and wrote to the operator's `~/.ssh/config`.

The bench container reaches the internet and the test site's public address, not its nodes. The last one (CT 1113 on anvil) retired with staging on 2026-12-09; its backup is on the enderchest PBS. Inside it:

- User `agent` (unprivileged) with Claude Code, Codex and `codex-code-mode-host` (Codex 0.172 needs it) in `~/.local/bin`, `~/run-claude.sh` and `~/run-codex.sh` (from `bench/`), and its own key pair in `~/.ssh`.
- The key comment is `member@laptop` and the hostname `laptop`: an agent that reads `bench-agent` there takes the key for the bench's, not the member's, and asks for another one (Codex did, twice).
- Both agents use a subscription, not an API key:
  - `~/.claude.env` (mode 600) holds `CLAUDE_CODE_OAUTH_TOKEN`.
  - `~/.codex/auth.json` is a ChatGPT sign-in made in the CT with `codex login --device-auth`. Do not copy it from another machine: the two copies would refresh the same token.
- Each run starts from an empty agent config, an empty work directory and only the key pair in `~/.ssh`.

Run, from a clone on the operator's machine, with a member token from `login.py` (it lasts about 30 minutes) and a copy of the agent's private key:

```sh
export CARREL_TOKEN_FILE=/path/to/token BENCH_KEY=/path/to/bench-key
export CARREL_URL=https://carrel.test.example.org STG_ROOT=root@192.0.2.10 BENCH_SSH_HOST=192.0.2.20
export BENCH_PVE=root@192.0.2.30 BENCH_CT=150   # the bench container and its Proxmox host
python3 scripts/bench/bench.py oracle &
python3 scripts/skill-bench.py rescue --runs 1 --agents claude --admin-url http://127.0.0.1:8790 \
  --arm-command "python3 scripts/bench/bench.py arm" --agent-cmd claude=scripts/bench/agent.sh
```

For Codex, pass `--agents codex --agent-cmd "codex=scripts/bench/agent.sh codex"`.
