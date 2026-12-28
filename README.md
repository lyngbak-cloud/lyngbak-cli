# lyngbak

Command-line client for the [Lyngbak](https://lyngbak.com) platform: create apps, deploy from a git repository, follow logs, and manage databases, buckets, static sites, stacks, private networks and the rest of the workspace from the terminal.

A single self-contained binary for macOS, Linux and Windows (amd64 and arm64).

## Install

**With Homebrew** (macOS and Linux):

```sh
brew install lyngbak-cloud/tap/lyngbak
```

**With Scoop** (Windows):

```powershell
scoop bucket add lyngbak https://github.com/lyngbak-cloud/scoop-bucket
scoop install lyngbak
```

**With the install script** (macOS and Linux):

```sh
curl -fsSL https://raw.githubusercontent.com/lyngbak-cloud/lyngbak-cli/main/install.sh | sh
```

It picks the archive for your machine, verifies its checksum and installs to `/usr/local/bin` (or `~/.local/bin` when that is not writable). `LYNGBAK_VERSION=v0.3.0` pins a release and `LYNGBAK_INSTALL_DIR` changes the target directory.

**From a release**: download the archive for your platform from [GitHub Releases](https://github.com/lyngbak-cloud/lyngbak-cli/releases), then:

```sh
tar -xzf lyngbak_*_darwin_arm64.tar.gz lyngbak
sudo mv lyngbak /usr/local/bin/
lyngbak version
```

Archives are `lyngbak_<version>_<os>_<arch>.tar.gz` for `darwin` and `linux` on `amd64` and `arm64`, and `lyngbak_<version>_windows_<arch>.zip` for Windows. Every release has a `checksums.txt` (SHA-256).

**From source** (Go 1.27 or newer):

```sh
git clone https://github.com/lyngbak-cloud/lyngbak-cli.git
cd lyngbak-cli
go build -o lyngbak ./cmd/lyngbak
```

## Get started

```sh
lyngbak login                 # approve this device in the browser; the token is stored in a 0600 file
lyngbak whoami
lyngbak apps create my-app
cd ~/code/my-app
lyngbak link my-app           # writes .lyngbak.yaml and a git remote
lyngbak deploy                # git push over SSH, build log streamed back
lyngbak deploy --upload       # or, without git: upload the folder, built the same way
lyngbak logs -f
```

`lyngbak login` shows a one-time code and opens a Lyngbak page where you approve the device; check that the page shows the same code. The token it gets expires after 90 days, and `lyngbak logout` revokes it. Over SSH or without a desktop, add `--no-browser` and open the printed URL on any device.

To use a token you already have, run `lyngbak login --paste`, or pipe it in (`pass show lyngbak | lyngbak login`). Create a personal API token at https://app.lyngbak.com/my_account#api_tokens, or a workspace token under workspace Settings → Developers. In CI, set `LYNGBAK_API_TOKEN` instead of logging in.

## Commands

| Area | Commands |
| --- | --- |
| Account and context | `login`, `logout`, `whoami`, `workspace`, `project` |
| Apps | `apps` (create, list, get, start, stop, restart, delete), `sizes` |
| Deploying | `link`, `deploy`, `deployments` (list, get, logs, redeploy, rollback, cancel), `logs`, `metrics` |
| App configuration | `vars`, `secret-files`, `domains`, `ports`, `scale`, `health-checks`, `previews` |
| App resources | `addons` (databases, caches, storage, logs, backups, replicas), `cronjobs` |
| Workspace resources | `computes`, `services`, `buckets`, `static`, `stacks` |
| Networking | `vpcs` (subnets, attachments, `vpn` gateways, devices, routes and site connections) |
| Logs | `log-receivers` (list, get, create, update, delete, test, retry, on, off, inherit, routing), `log-storage` (on, off, inherit) |
| Admin | `webhooks`, `credentials` (registry, git), `billing` (usage, credits, limits, spend limit, your orders, your budget), `approvals` (purchases waiting for a billing holder) |
| Shell | `completion`, `version` |

`lyngbak <command> --help` describes every command and flag.

## How the CLI picks its target

Commands act in one workspace and, where relevant, one project and app. Each is taken from the first of:

1. a flag (`-w/--workspace`, `--project`, `--app` or the positional argument)
2. an environment variable (`LYNGBAK_WORKSPACE`, `LYNGBAK_PROJECT`, `LYNGBAK_APP`)
3. `.lyngbak.yaml` in the repository, written by `lyngbak link`
4. the workspace pinned by `lyngbak login` / `lyngbak workspace use`
5. an interactive picker, when running in a terminal

A linked repository always acts in its own workspace. A flag or variable naming a different workspace than the link is refused rather than mixed.

## Logs

`lyngbak logs` reads the logs Lyngbak stores. A log receiver sends them to your own OpenSearch or Elasticsearch as well, or instead:

```sh
pass show search | lyngbak log-receivers create search --endpoint https://search.example.com:9200 \
  --index 'logs-{app}' --auth basic --credentials-file -    # username=... and password=... lines
lyngbak log-receivers test search                           # waits for the answer; fails unless it arrived
lyngbak log-receivers get search                            # settings, delivery state, last error, waiting lines
lyngbak log-receivers off search --project staging          # or --app, --service, or --all
lyngbak log-storage off --app my-app                        # Lyngbak no longer keeps this app's new lines
lyngbak log-receivers routing                               # where the logs of everything go
```

The closest setting wins: the app or service, then its project, then the workspace; `inherit` clears one. `on` and `off` need one of `--project`, `--app`, `--service` or `--all` (the whole workspace), `inherit` one of the first three; a linked directory, a saved project, `LYNGBAK_APP` and `LYNGBAK_PROJECT` play no part. `off --all`, and any change after which some logs would be kept nowhere, asks first and names the apps; `--yes` skips the question and prints them as a warning. Logs on the free tier are always stored and never sent. These commands need a personal sign-in or token, because a workspace API token cannot hold the permission.

## Safety

- Anything that deletes data, restarts workloads or affects live traffic asks first and names what is affected; `--yes` skips the prompt. Without a terminal and without `--yes`, the command refuses.
- Anything that costs money shows the price and asks first.
- A purchase that would take you past your spend budget in a workspace is not made: a workspace billing holder is asked to approve it, and the error names the approval. `lyngbak approvals get UUID` shows the decision; once approved, the purchase runs on its own, and running the command again does not buy it twice. `lyngbak approvals list` lists the approvals your purchases asked for, and `lyngbak billing budget` shows what you may still buy and what the workspace's Usage Billing has left under its spend limit.
- Every create or purchase carries an `Idempotency-Key`. If its answer is lost or takes longer than 30 seconds, the CLI asks again with the same key, for up to two minutes, and the API answers with the first result instead of creating a second one. File uploads are sent once.
- Secrets returned by the API (connection strings, access keys, env var values) are masked unless you pass `--reveal`.
- Secret input (registry tokens, pre-shared keys, VPN keys) comes from a file or a pipe, never a flag value. The credentials of a log receiver can also come from a prompt or the environment.

## Scripting

- `-o json` on any list or get command prints the API objects as JSON (an array for lists). `LYNGBAK_OUTPUT=json` makes it the default for those commands. Commands that change things print text only, and refuse `-o json`.
- Exit codes:

  | Code | Meaning |
  | --- | --- |
  | 0 | success |
  | 1 | other failure, such as a log receiver test that did not arrive |
  | 2 | usage error (unknown flag or command, wrong arguments, missing confirmation) |
  | 3 | not authenticated |
  | 4 | not found |
  | 5 | permission denied |
  | 6 | network failure, API rejection, or a log receiver test that proves nothing (no answer in time, not tried, or earlier settings) |
  | 7 | cancelled, such as Ctrl-C while a log receiver test waits |

## Shell completion

```sh
source <(lyngbak completion zsh)          # or bash; fish: lyngbak completion fish | source
```

`lyngbak completion --help` shows how to install it permanently. Completion also suggests app, workspace and project names; it stays silent when offline or signed out.

## Environment variables

| Variable | Purpose |
| --- | --- |
| `LYNGBAK_API_TOKEN` | API token, instead of the stored credential |
| `LYNGBAK_WORKSPACE` | workspace UUID |
| `LYNGBAK_PROJECT` | project name or UUID |
| `LYNGBAK_APP` | app name or UUID |
| `LYNGBAK_REGION` | default region for create commands |
| `LYNGBAK_COMPUTE` | default compute for create commands |
| `LYNGBAK_LOG_RECEIVER_USERNAME`, `_PASSWORD`, `_API_KEY`, `_ACCESS_KEY_ID`, `_SECRET_ACCESS_KEY`, `_REGION`, `_SERVICE` | credentials for `log-receivers create` and `update`, instead of `--credentials-file` or a prompt |
| `LYNGBAK_OUTPUT` | `table` or `json` for list and get commands |

## Development

```sh
go build ./...
go vet ./...
gofmt -l cmd internal
go test -race ./...
git config core.hooksPath .githooks      # pre-commit runs gofmt, vet and tests
```

Releases are built by GoReleaser when a `v*` tag is pushed (`.github/workflows/release.yml`).

## License

MIT, see [LICENSE](LICENSE).
