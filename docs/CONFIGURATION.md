# Configuration reference

This page lists what badil reads and writes: the gitops repo files, every key of `badil.yaml`, the preview file, what a service repo provides, and the server's environment variables. How these pieces work together is in [Architecture](ARCHITECTURE.md).

## Gitops repo files

The gitops repo holds two kinds of files:

```
badil.yaml                       # read by badil only: services, their chart settings, image tag format and paths, dependencies, needs, namespace metadata, optional preview block
previews/<slug>/values.yaml      # written by badil, read by preview-apps: apiVersion badil.dev/v1beta1, self-contained
```

`badil.yaml` is the only preview config. badil is its only reader, and writes everything a renderer needs into each preview file, chart settings and image tags included. `badil.yaml` lives at the repo root, at a fixed path.

The renderer reads only the preview file (plus the ApplicationSet's `argocdNamespace`), so it is swappable on the preview file alone. [Preview contract](CONTRACT.md) publishes `previews/<slug>/values.yaml` for any renderer: its schema, lifecycle, conformance fixtures and a renderer's obligations.

## `badil.yaml`

Every key, with its default:

```yaml
# badil.yaml
imageTag: "sha-{sha7}"          # optional, default "{sha}": image tag format of every service
namespace:                      # optional: extra metadata of every preview Namespace
  labels:                       # string values; a label the chart sets is refused
    pod-security.kubernetes.io/enforce: baseline
  annotations: {}               # string values; argocd.argoproj.io/sync-wave is refused
services:                       # required, non-empty: the service catalog, in catalog order
  backend-1:
    repo: https://github.com/acme/backend-1.git   # required, non-empty string
    branch: master              # optional, default "main": the branch badil writes into each preview entry, and the PR-comment badge
    imageTag: "{sha8}-amd64"    # optional: overrides the root imageTag for this service
    chart:                      # optional: how the service's chart is rendered, every key optional
      path: deploy/helm         # default "k8s/": chart path in the service repo
      imageTagParam: image.tag  # default "app.image.tag": Helm parameter set to the image tag
      hostParam: ingress.hostname   # default "app.ingress.host": Helm parameter set to the preview host
      valueFiles:               # default none: extra values files, applied in order
        - values-preview.yaml
    needs: [postgres]           # optional: the services and dependencies it calls (see Needs)
    paths: ["api/**", "libs/common/**"]   # optional: globs of the files of its repo that belong to it (see Path filters)
  front:
    repo: https://github.com/acme/front.git
    needs: [backend-1]
dependencies:                   # optional: upstream charts deployed in every preview, in this order
  postgres:
    chart: oci://registry-1.docker.io/bitnamicharts/postgresql   # an oci:// chart reference: repo must be absent
    version: 16.4.2             # required: the chart version
    values: {auth: {password: preview}}   # optional: any mapping, passed as the chart's values
    valueFiles: [deps/postgres.yaml]      # optional: values files, paths from the gitops repo root
  mailpit:
    repo: https://jouve.github.io/charts  # required when chart is not oci://: an https:// Helm repository
    chart: mailpit              # the chart name in repo
    version: 0.20.0
    hostParam: ingress.hostname # required when exposed: Helm parameter set to the preview host
    # needs: [...]              # optional on a dependency too
preview:                        # optional: preview label, preview cap, Argo CD link and per-preview URLs (URLs off without domain)
  label: preview                # optional, default "preview": the PR label that creates the preview
  maxPreviews: 10               # optional, default no cap: deploys that would create a preview past it are refused
  keep: [staging]               # optional: previews never deleted for having no pin or by the TTL
  argocdURL: https://argocd.example.com   # optional: the Argo CD UI; the PR comment links the preview's Applications
  domain: 127.0.0.1.nip.io      # lowercase bare domain: no scheme, no path, no leading or trailing dot
  tls: false                    # optional, default true: https or http in the PR-comment links only
  expose:                       # services and dependencies that get a host and a link
    front: {}                   # entry value: empty, {} or {path: ...}
    backend-1:
      path: /docs               # optional, default "/": PR-comment link only
    mailpit: {}
```

### Loading and validation

badil reads `badil.yaml` on every deploy, reconcile, teardown and sweep.

badil rejects these:

- an unknown or repeated key at any level;
- a service name that is not a string;
- a `services` entry that is not a mapping.

A malformed file fails `/v1/deploy` and makes every reconcile log `preview reconcile failed`. The error is prefixed `badil.yaml:` and names the offending key. A missing file fails the same way (`gitops: not found`).

An `expose` entry for a name that is neither in `services` nor in `dependencies` is ignored.

### `imageTag`

`imageTag` and `services.<name>.imageTag` are an image tag format. A service's own `imageTag` wins over the root one, which defaults to `{sha}`.

A format is made of these parts:

- an optional prefix;
- one placeholder: `{sha}`, `{sha7}` or `{sha8}`;
- an optional suffix.

It uses only `[a-zA-Z0-9_.-]`, the prefix does not start with `.` or `-`, and it is at most 93 characters. Quote it: an unquoted `{sha}` is a YAML mapping.

badil expands it into each entry's `imageTag`:

| Placeholder | Pinned (`commitSha` set) | Branch-tracking |
|---|---|---|
| `{sha}` | `commitSha` as written | `${ARGOCD_APP_REVISION}` |
| `{sha7}` | first 7 characters of `commitSha` | `${ARGOCD_APP_REVISION_SHORT}` |
| `{sha8}` | first 8 characters of `commitSha` | `${ARGOCD_APP_REVISION_SHORT_8}` |

Argo CD replaces the branch-tracking variables with the revision it syncs.

`/v1/deploy` accepts any `commit_sha`. Send the full SHA, or a `{sha7}`/`{sha8}` tag will not match the one CI pushed.

See [Pinned and branch-tracking services](ARCHITECTURE.md#pinned-and-branch-tracking-services).

### `namespace`

`namespace.labels` and `namespace.annotations` are added to every preview Namespace, after the chart's own. The chart sets the labels `app.kubernetes.io/name`, `app.kubernetes.io/instance`, `app.kubernetes.io/managed-by` and `badil.dev/preview`, and the annotation `argocd.argoproj.io/sync-wave`.

Keys and values are strings, and an empty value is allowed. A null, a number or a boolean is rejected, as is a key the chart sets. An empty block writes nothing.

### `services.<name>.repo` and `services.<name>.branch`

Both accept any YAML string: `branch: yes` is the branch `yes`, since `badil.yaml` never reaches Helm. They reject a number, a boolean, a null, a mapping or a sequence.

A PR's repository path (`owner/repo` on GitHub) maps to the services whose `repo` is `<GITHUB_URL>/<owner>/<repo>`, `https://github.com/<owner>/<repo>` by default (see [`GITHUB_URL`](#server-environment-variables)). The match is case-insensitive, with or without a trailing `/` or `.git`. URLs on another host and other URL forms (SSH) never match, so the label flow never deploys those services.

### `services.<name>.chart`

All `chart` keys are optional. badil writes each into the preview file with its default applied.

- `path`, `imageTagParam` and `hostParam` must be non-empty strings.
- `valueFiles` must be a non-empty list of non-empty strings.
- A null `chart` or a null key is rejected; omit it to use the defaults.

What the chart must provide is in [Service repo contract](#service-repo-contract).

### `services.<name>.needs` and `dependencies.<name>.needs`

Both are non-empty lists of names of services or dependencies of `badil.yaml`. Cycles are allowed.

badil rejects an unknown name, a repeated name, the entry's own name and an empty list. The error names the key's path, for example `badil.yaml: services.front.needs: "cache" is neither a service nor a dependency`.

See [Dependencies and needs](ARCHITECTURE.md#dependencies-and-needs), and the rules in [Needs](SERVICES.md#needs).

### `services.<name>.paths`

`paths` is a non-empty list of glob patterns, relative to the service's repo root. badil matches them against the paths of the files a PR changes, with `/` separators, by [doublestar](https://github.com/bmatcuk/doublestar) v4:

- `*` matches within a path segment;
- `**` matches across segments: `api/**` is every file under `api/`;
- `?`, `[...]` and `{a,b}` work as in a shell.

These errors are possible, `<i>` being counted from 0:

| Value | Error |
|---|---|
| a null, a value that is not a list, an empty list, an empty string or an item that is not a string | `badil.yaml: services.<name>.paths must be a non-empty list of non-empty strings` |
| a malformed pattern | `badil.yaml: services.<name>.paths[<i>]: invalid pattern "<p>"` |
| a pattern that starts with `./` or `/`, or ends with `/` | `badil.yaml: services.<name>.paths[<i>]: pattern "<p>" never matches: paths are relative to the repository root, with no leading "./" or "/" and no trailing "/"` |

The last pattern never matches, since GitHub lists changed files relative to the repository root.

See [Path filters](ARCHITECTURE.md#path-filters), and the rules in [Path filters](SERVICES.md#path-filters).

### `dependencies`

`dependencies.<name>` needs `chart` and `version`, both non-empty strings. Quote a version YAML reads as a number, such as `"1.0"`.

The chart source depends on `chart`:

- A `chart` starting with `oci://` is an OCI chart reference, with a host, and `repo` must be absent.
- Any other `chart` is a chart name. `repo`, an `https://` Helm repository URL with a host, is then required.

The other keys are optional:

- `values` is any mapping.
- `valueFiles` is a non-empty list of non-empty strings.
- `hostParam` is a non-empty string. An exposed dependency without `hostParam` is rejected, as no Helm parameter is known to set its host.

A dependency name must be unique and must not be a service name: both become `<slug>-<name>` Applications.

The per-preview AppProject allows only the preview namespace as destination, and only `Namespace` as a cluster-scoped kind, for dependencies as for services. Argo CD refuses a chart that renders cluster-scoped resources (a ClusterRole, a CRD) or targets another namespace. Pick a chart, or values, that render only namespaced resources in the release namespace. badil does not work around it.

A private chart registry or Helm repository needs an Argo CD repository credential, which you set up: badil passes no credential.

See [Dependencies and needs](ARCHITECTURE.md#dependencies-and-needs), and how they are rendered in [Dependencies](SERVICES.md#dependencies).

### `preview.label`

`preview.label` must be a non-empty string. It is matched case-insensitively, like GitHub label names. `<label>:<name>` labels name the preview (see [Target preview](EVENTS.md#target-preview)).

### `preview.maxPreviews`

`preview.maxPreviews` must be a YAML integer of at least 1. A string (`"3"`), `0`, a negative number or a float is rejected. A null or empty value means unset. It does not need `preview.domain`.

See [Preview cap](EVENTS.md#preview-cap).

### `preview.keep`

`preview.keep` lists the slugs of long-lived previews, such as a demo or a staging preview, that PRs deploy into. It must be a YAML list of strings. A null value means unset, and `[]` keeps nothing. badil rejects, with the key `preview.keep`:

- a value that is not a list: `must be a list of preview slugs`;
- an entry that is not a string, such as a mapping, a list, `123`, `true` or an unquoted date: `entry N is not a string`, N its position in the list, from 1;
- an entry that is not a slug as badil makes it from a branch or label name: `entry "<entry>" is not a preview slug (lowercase a-z, 0-9 and single dashes, at most 53 characters)`. `staging` and `team-a-demo` are slugs; `Staging`, `team a`, `-x` and the empty string are not;
- an entry listed twice: `entry "<entry>" is listed twice`.

A kept preview is never deleted by the cleanup sweep for having no pinned service (rule 1) or for having no deploy within `CLEANUP_TTL` (rule 2), and the read API gives it no `expiresAt`. When its last pinned PR is torn down (merged, closed or unlabelled), its file stays, every service tracking its branch, as when other pins remain (see [Unpin, update or delete](CLEANUP.md#unpin-update-or-delete)). Everything else is unchanged: PRs pin and unpin services in it, the sweep's rule 3 and step 4 apply, a merged PR's service returns to its branch, and it counts toward `preview.maxPreviews`.

Only a PR creates a kept preview: the first PR that deploys to its slug, through a `<label>:<name>` label or a branch of that name. badil does not create a listed preview that no PR asked for.

Removing a slug from `preview.keep` puts its preview back under the normal rules at the next sweep: with no pin it is deleted by rule 1, otherwise the TTL counts from its newest `updated-at`.

### `preview.argocdURL`

`preview.argocdURL` is the base URL of the Argo CD UI. It must be a string holding an absolute `http` or `https` URL with a host, and these limits apply:

- a path such as `/argocd` is allowed;
- no credentials (`user:password@`);
- no query or fragment;
- only URL characters as written: no space, parenthesis or other character that needs percent-encoding (write `%20`, not a space).

A trailing `/` is removed. Any other value is rejected, with `preview.argocdURL` in the error. A null means unset. It does not need `preview.domain`.

When set, the preview's PR comment ends, before the `---` line, with this link:

``🔎 [All apps in Argo CD](<argocdURL>/applications?labels=app.kubernetes.io%2Finstance%3D<slug>)``

It opens Argo CD's application list filtered on the label `app.kubernetes.io/instance=<slug>`, with its live sync and health status. Every service and dependency Application of the preview carries that label. Only that comment carries the link, not the teardown, expiry or refusal comments.

Setting or changing it writes no preview file. A comment gets the link at its next refresh: a deploy, a teardown that keeps the preview, or a sync that refreshes comments.

badil does not check that the URL is reachable, and Argo CD asks for a login as usual.

## Per-preview URLs

`preview.domain`, `preview.tls` and `preview.expose` give each exposed service of a preview the host `<service>-<slug>.<domain>`. One wildcard DNS record (and, for TLS, one wildcard certificate) for `*.<domain>` covers every preview.

badil uses the host in two places:

- It writes the host into each exposed entry's `host` in `values.yaml`. `preview-apps` passes it to the service's Application as the Helm parameter named by the entry's `chart.hostParam` (`app.ingress.host` by default).
- It appends ` · [<host><path>](<scheme>://<host><path>)` to the service's line in the PR comment.

`tls` only picks the link scheme. Ingress TLS, the ingress class and annotations stay in the service chart. Services not in `expose` (non-HTTP services, for example) get no host and no link.

### Length caps

Two values are cut when too long, and a hash of the full value (6 hex characters) is appended:

- a slug longer than 53 characters: Helm's release-name limit, which Argo CD hits through the ApplicationSet's `releaseName`;
- a `<service>-<slug>` host label longer than 63 characters: the DNS label limit.

For example, the branch `feature/very-long-branch-name-that-keeps-going-and-going-past-the-helm-limit` gets the slug `feature-very-long-branch-name-that-keeps-going-5bec34`. The service `front-office-web` in it gets the host `front-office-web-feature-very-long-branch-name-that-keep-395ff3.<domain>`.

### Upgrade order

Upgrade badil (0.10.0 or later) first, then `preview-env` (0.3.0 or later). `preview-env` 0.3.0 reads only `host`, so an entry without it gets no ingress host. Preview files written by an older badil carry no `host` until their next write (deploy or sweep).

## Preview limits

badil and the `preview-apps` chart create no quota or policy objects. Per-preview limits belong to the cluster's policy layer. It selects preview namespaces by the label `badil.dev/preview`, or by labels set in `namespace` of `badil.yaml`.

[`examples/kyverno/preview-guardrails.yaml`](../examples/kyverno/preview-guardrails.yaml) is one Kyverno `GeneratingPolicy` (Kyverno v1.19.0 or later).

It creates a ResourceQuota, a LimitRange and an ingress NetworkPolicy in every preview namespace, and keeps them in sync with the policy. Kyverno creates them, not Argo CD, so the `previews` AppProject is unchanged. Teardown deletes them with the namespace.

A quota on compute resources (`requests.cpu`, `requests.memory`, `limits.memory`) refuses pods that do not set them. A chart that sets no `resources` relies on LimitRange defaults: ship a LimitRange with default requests and limits next to such a quota, as the example does.

## Namespace guard

The namespace guard is an optional ValidatingAdmissionPolicy and ValidatingAdmissionPolicyBinding, both named `badil-namespace-guard`, shipped in [`examples/namespace-guard/`](../examples/namespace-guard/README.md), not in the chart. The policy refuses any `UPDATE` or `DELETE` of a Namespace by the renderer's ServiceAccount unless the namespace already carries the label `badil.dev/preview`, with the message `namespace is not a badil preview`. It covers every namespace that identity updates or deletes, so the renderer must manage no namespace other than previews. It needs Kubernetes 1.30 or later. Setup: [Namespace guard](INSTALL.md#namespace-guard-optional).

## Preview file

badil writes `previews/<slug>/values.yaml`. [Preview contract](CONTRACT.md#v1beta1-file) defines every field and the strict rules of v1beta1. When badil writes it is in [Preview file writes](SERVICES.md#preview-file-writes).

```yaml
# previews/feature-pricing/values.yaml: every field in CONTRACT.md
apiVersion: badil.dev/v1beta1
gitopsRepoURL: https://github.com/acme/gitops.git
services:
  - name: backend-1             # pinned: deployed at commitSha
    repoURL: https://github.com/acme/backend-1.git
    branch: master
    commitSha: "<sha>"
    imageTag: "<sha8>-amd64"
    chart: {path: deploy/helm, imageTagParam: image.tag, hostParam: ingress.hostname}
    host: backend-1-feature-pricing.127.0.0.1.nip.io
    metadata: {pr-url: https://github.com/acme/backend-1/pull/42}   # and the PR's other keys
  - name: front                 # no commitSha: tracks its branch
    repoURL: https://github.com/acme/front.git
    branch: main
    imageTag: sha-${ARGOCD_APP_REVISION_SHORT}
    chart: {path: k8s/, imageTagParam: app.image.tag, hostParam: app.ingress.host}
dependencies:
  - name: postgres
    chart: {repoURL: oci://registry-1.docker.io/bitnamicharts/postgresql, version: 16.4.2}
```

The file is self-contained. A renderer needs only it to know each service's repo, revision, image tag and chart settings, each dependency's chart, version and values, and the namespace metadata.

### `preview-apps` values

The ApplicationSet passes the preview file as the only value file of `preview-apps`, and its `argocdNamespace` as a parameter. `preview-apps` creates its AppProject and Applications in the namespace set by `argocdNamespace` (default `argocd`).

`preview-apps` ships `values.schema.json`, generated from badil's Go types (`make schema`). Helm validates the values (the preview file and `argocdNamespace`) against it on every render, and Argo CD shows a sync error. A violation fails the render with the field's JSON pointer, for example `at '': missing property 'apiVersion'`. CI fails when the schema is out of date.

The root is closed. A key other than `apiVersion`, `gitopsRepoURL`, `namespace`, `services`, `dependencies` and `argocdNamespace` fails the render, for example a leftover `serviceRepos` or `preview`, with `at '': additional properties '<key>' not allowed`. A missing `gitopsRepoURL` or `dependencies` fails it too.

## Service repo contract

The `preview-apps` chart ([`application.yaml`](../charts/preview-apps/templates/application.yaml)) renders one Argo CD Application per entry of the preview file, from the entry's `repoURL` and `branch`. Each service repo provides the following, with its `badil.yaml` override:

| Item | Default | Override in `badil.yaml` |
|---|---|---|
| A Helm chart | at `k8s/` | `services.<name>.chart.path` |
| A branch, used as `targetRevision` by branch-tracking services | `main` | `services.<name>.branch` |
| A Helm parameter for the image tag | `app.image.tag` | `services.<name>.chart.imageTagParam` |
| Images tagged as the service's `imageTag` format renders the git commit SHA | the full SHA | `services.<name>.imageTag` |
| For services in `preview.expose`: ingress enabled, and a Helm parameter setting the ingress host | `app.ingress.host` | `services.<name>.chart.hostParam` |
| Extra values files, applied in order | none | `services.<name>.chart.valueFiles` |

The defaults suit a chart whose values nest under `app:` (for example a chart depending on another as alias `app`); any other chart sets `chart.imageTagParam` and `chart.hostParam`.

Pinned services use the PR head SHA (label flow) or the `commit_sha` sent to `/v1/deploy` as image tag source. Branch-tracking services use the revision Argo CD syncs.

An exposed service without ingress, or without the host parameter, gets a dead PR-comment link. A service whose image is not built per commit (for example a database) may ignore the image tag parameter.

Argo CD joins a relative values file path to the chart path, and a path starting with `/` to the repo root. A missing file fails the sync.

`hostParam` is passed as a Helm `--set`, key verbatim. A list-indexed name such as `ingress.hosts[0].host` replaces the chart's default list. The full list (with its `paths`) and `ingress.enabled: true` must then come from a file in `valueFiles`, and the parameter only sets that element's field.

The ApplicationSet example sources `preview-apps` from an OCI registry (`oci://` with `path: "."`), which requires Argo CD 3.1 or later.

## Server environment variables

badil reads these environment variables:

| Variable | Required | Default | Description |
|---|---|---|---|
| `FORGE` | no | `github` | the forge hosting the service repos, one of: `github`. It picks the forge's settings below and the webhook route, `POST /webhooks/<FORGE>`. Any other value fails at start with `FORGE must be one of: github, got "<value>"`. In the chart, `config.forge` |
| `GITHUB_APP_ID` | yes, with `FORGE=github` | | GitHub App ID |
| `GITHUB_PRIVATE_KEY_PATH` or `GITHUB_PRIVATE_KEY` | yes, one of them, with `FORGE=github` | | GitHub App private key: PEM file path or inline PEM |
| `GITHUB_WEBHOOK_SECRET` | yes, with `FORGE=github` | | GitHub App webhook secret |
| `GITHUB_INSTALLATION_ID` | yes, with `FORGE=github` | | the only installation badil accepts webhooks from. `badil serve` checks the App ID, key and installation ID at start and exits with `github app check: …` when one is wrong or GitHub does not answer within 30 s. |
| `GITOPS_REPO_URL` | yes | | the gitops repo's http(s) clone URL, e.g. `https://github.com/acme/gitops.git`: no credentials, query or fragment, and a repository path of at least two segments. Its path without the leading `/`, a trailing `/` and a trailing `.git` is the repo's full name (`acme/gitops`) |
| `GITOPS_REPO_TOKEN` | yes | | token of badil's git calls to the gitops repo (clone, ls-remote, fetch, push), sent as HTTP basic auth: a token with Contents write on the gitops repo. Unset or empty, badil fails at start with `GITOPS_REPO_TOKEN is required`. In the chart, it is the required `gitops-repo-token` key of `existingSecret`. See [Gitops repo credentials](#gitops-repo-credentials) |
| `GITOPS_REPO_USERNAME` | no | the forge's default: `x-access-token` on GitHub | basic-auth username sent with `GITOPS_REPO_TOKEN`. In the chart, `config.gitopsRepoUsername` |
| `GITOPS_COMMIT_NAME` | no | unset: badil's identity on the forge, the App's bot `<slug>[bot]` on GitHub | name of the author and committer of the gitops commits. Set with `GITOPS_COMMIT_EMAIL` or not at all: one without the other fails at start. Required with `GITOPS_SIGNING_KEY`. In the chart, `config.gitopsCommitName` |
| `GITOPS_COMMIT_EMAIL` | no | unset: badil's identity on the forge, the App's bot `<id>+<slug>[bot]@users.noreply.<GITHUB_URL host>` on GitHub | email of the author and committer of the gitops commits, set with `GITOPS_COMMIT_NAME`. Required with `GITOPS_SIGNING_KEY`, and then an identity of that key. In the chart, `config.gitopsCommitEmail` |
| `GITOPS_SIGNING_KEY` | no | unset: unsigned commits | an ASCII-armored OpenPGP private key without passphrase that signs every gitops commit badil creates. In the chart, it is the optional `gitops-signing-key` key of `existingSecret`. See [Signed commits](#signed-commits) |
| `GITHUB_URL` | no, with `FORGE=github` | `https://github.com` | web base of the GitHub host: an http(s) URL with no path, credentials, query or fragment (its scheme and host are lowercased, and a default port and a trailing `/` are dropped). Service repos match a PR's repo as `<GITHUB_URL>/<owner>/<repo>`, PR URLs are read as `<GITHUB_URL>/<owner>/<repo>/pull/<n>`, and the gitops commits' bot email, without `GITOPS_COMMIT_EMAIL`, is `<id>+<slug>[bot]@users.noreply.<GITHUB_URL host>`. In the chart, `config.githubURL` |
| `GITHUB_API_URL` | no, with `FORGE=github` | `https://api.github.com/` | API base of the GitHub host, used by every GitHub API call and installation token request: an http(s) URL with no credentials, query or fragment. `api/v3/` is appended to a base whose path does not end with `/api/v3/` and whose host neither starts with `api.` nor contains `.api.`: `https://ghe.example.com` and `https://ghe.example.com/api/v3/` both call `https://ghe.example.com/api/v3/`. In the chart, `config.githubAPIURL` |
| `GITHUB_OIDC_AUDIENCE` | no, with `FORGE=github` | unset: off | `serve` only: the audience a GitHub Actions ID token must carry to be accepted as a `/v1` Bearer credential, any non-empty string, matched exactly; badil's public URL is recommended. Set, the `GET /v1` routes are served even without a static token, and a verified job reads only its own repository's previews (see [OIDC callers](API.md#oidc-callers)). The tokens' issuer is derived from `GITHUB_URL`: `https://token.actions.githubusercontent.com` for `https://github.com`, `https://token.actions.<subdomain>.ghe.com` for `https://<subdomain>.ghe.com` (GHE.com, best effort: from GitHub's docs, not tested on a GHE.com tenant), else `<GITHUB_URL>/_services/token` (GitHub Enterprise Server); an enterprise issuer customised with the enterprise's slug is not supported. badil reads the issuer's discovery document and keys on the first token it verifies, not at start. In the chart, `config.githubOIDCAudience` |
| `GITHUB_OIDC_DEPLOY` | no, with `FORGE=github` | `false` | `serve` only: a boolean (`true`, `false`, `1`, `0`, …) letting a verified GitHub Actions job deploy its own repository's services through `POST /v1/deploy`, which is then served even without `BADIL_DEPLOY_TOKEN`. Any other value fails at start with `GITHUB_OIDC_DEPLOY must be a boolean: <error>`; `true` without `GITHUB_OIDC_AUDIENCE` fails at start with `GITHUB_OIDC_DEPLOY requires GITHUB_OIDC_AUDIENCE`. A job never runs `POST /v1/sync`. In the chart, `config.githubOIDCDeploy` |
| `GITOPS_CLONE_DIR` | no | unset: a temporary directory per process, removed on exit | directory of the gitops repo's git clone, removed and cloned again on start; the chart sets `/var/lib/badil/gitops`, on an `emptyDir` |
| `BADIL_DEPLOY_TOKEN` | no | unset | bearer token for `/v1/deploy` and `/v1/sync`, which answer 404 when it is unset (`/v1/deploy` is also served with `GITHUB_OIDC_DEPLOY=true`); also grants the `GET /v1` routes |
| `BADIL_READ_TOKEN` | no | unset | `serve` only: bearer token of the `GET /v1` routes ([`/v1/previews`](API.md#get-v1previews), [`/v1/wait`](API.md#get-v1wait)); `BADIL_DEPLOY_TOKEN` grants them too. With neither set, nor `GITHUB_OIDC_AUDIENCE`, they answer 404. In the chart, it is the optional `read-token` key of `existingSecret` |
| `LISTEN_ADDR` | no | `:8080` | API and webhook listener |
| `METRICS_ADDR` | no | `:9090` when unset | Prometheus `/metrics` listener; set to `""` to disable `/metrics` |
| `BADIL_STATUS_TOKEN` | no | unset | `serve` only: bearer token of the renderer's status callback; enables `/webhooks/status`, which answers 404 when unset |
| `POD_NAMESPACE` | no | unset: status kept in memory only | `serve` only: the namespace where badil keeps each preview's status as a ConfigMap, through the in-cluster Kubernetes config. Without it, or outside a cluster, the status is not persisted and badil logs `status persistence disabled` at start. The chart sets it to the release namespace |
| `CLEANUP_INTERVAL` | no | unset: no in-server sweep | `serve` only: how often the in-server sweep runs, a Go duration of at least `1m` (e.g. `1h`) |
| `CLEANUP_TTL` | no | unset: no expiry | `serve` only, when `CLEANUP_INTERVAL` is set: sweep expiry, a Go duration (e.g. `168h`) |

### Gitops repo credentials

badil's git calls to the gitops repo (clone, ls-remote, fetch, push) authenticate with `GITOPS_REPO_TOKEN`, sent as HTTP basic auth with `GITOPS_REPO_USERNAME` (default: the forge's, `x-access-token` on GitHub). The GitHub App never writes to the gitops repo. The token needs Contents write on the gitops repo. On GitHub, use a fine-grained personal access token of a machine user, a GitHub account for badil alone, with access to the gitops repo only and Contents read and write. The username each host accepts with a token:

| Host | Token | Username |
|---|---|---|
| GitHub | personal access token | `x-access-token`, or any non-empty username |
| GitLab | personal, project or group access token | `x-access-token`, or any non-blank username |
| GitLab | deploy token | the deploy token's own username |
| Gitea | access token or deploy token | any, `x-access-token` included |

A push runs as the token's owner: a branch rule on the gitops repo that badil must bypass has to name that user (the machine user on GitHub). badil reads the token once at start: to rotate it, update the Secret and restart badil.

Without `GITOPS_COMMIT_NAME` and `GITOPS_COMMIT_EMAIL`, the commits' author and committer are the App's bot whatever the token. Set both to commit as another identity, the machine user's for signed commits.

### Signed commits

With `GITOPS_SIGNING_KEY`, badil signs every gitops commit it creates with that OpenPGP key, for a gitops branch that requires signed commits. Only GPG keys are supported, without passphrase. badil checks at start, and does not start, when the key does not parse, holds not exactly one private key that can sign, is passphrase-protected, or has no identity whose email is `GITOPS_COMMIT_EMAIL`.

GitHub marks a commit pushed with git Verified only when its committer email is both an identity of the signing key and a verified email of the GitHub account that holds the key: an email on no account shows `no_user`, an email of the account that is not verified shows `bad_email`. A bot's pushed commits are never Verified, so on GitHub:

1. Generate a GPG key without passphrase whose identity email is a verified email of the machine user, for example its `<login>@users.noreply.github.com`.
2. Add the key's public part to the machine user's GitHub account as a GPG key, and check that GitHub's key list shows that email as verified.
3. Set `GITOPS_COMMIT_NAME` to the machine user's name, `GITOPS_COMMIT_EMAIL` to that email, and `GITOPS_SIGNING_KEY` to the armored private key (`gpg --armor --export-secret-keys <key-id>`).

badil accepts a key whose email is not verified on GitHub: its commits then show `bad_email`, and a branch that requires signed commits rejects the push, whose error badil logs.

### GitHub App

The GitHub App needs these permissions: Contents R, Pull requests W, Metadata R, and Issues R (optional: the `/preview redeploy` command; GitHub delivers `issue_comment` only to an App with at least Issues read). Contents read is only for the `push` event, which GitHub delivers to an App with at least Contents read; badil writes to the gitops repo with `GITOPS_REPO_TOKEN`, not as the App.

It subscribes to the events `pull_request` and `push`, and optionally `issue_comment` for the [`/preview redeploy`](EVENTS.md#pr-commands) command. Installation events are delivered automatically.
