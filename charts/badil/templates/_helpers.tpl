{{/*
Resource name.
*/}}
{{- define "badil.fullname" -}}
{{- .Release.Name -}}
{{- end -}}

{{/*
Common labels.
*/}}
{{- define "badil.labels" -}}
app.kubernetes.io/name: badil
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: badil-{{ .Chart.Version }}
{{- end -}}

{{/*
Selector labels.
*/}}
{{- define "badil.selectorLabels" -}}
app.kubernetes.io/name: badil
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/*
Container image.
*/}}
{{- define "badil.image" -}}
{{- printf "%s:%s" .Values.image.repository (.Values.image.tag | default .Chart.AppVersion) -}}
{{- end -}}

{{/*
Server environment.
*/}}
{{- define "badil.env" -}}
{{- $secret := required "existingSecret is required" .Values.existingSecret -}}
- name: FORGE
  value: {{ required "config.forge is required" .Values.config.forge | quote }}
- name: GITHUB_APP_ID
  value: {{ required "config.githubAppId is required" .Values.config.githubAppId | int64 | quote }}
- name: GITHUB_INSTALLATION_ID
  value: {{ required "config.githubInstallationId is required" .Values.config.githubInstallationId | int64 | quote }}
- name: GITOPS_REPO_URL
  value: {{ required "config.gitopsRepoURL is required" .Values.config.gitopsRepoURL | quote }}
{{- with .Values.config.gitopsRepoUsername }}
- name: GITOPS_REPO_USERNAME
  value: {{ . | quote }}
{{- end }}
{{- with .Values.config.gitopsCommitName }}
- name: GITOPS_COMMIT_NAME
  value: {{ . | quote }}
{{- end }}
{{- with .Values.config.gitopsCommitEmail }}
- name: GITOPS_COMMIT_EMAIL
  value: {{ . | quote }}
{{- end }}
{{- with .Values.config.githubURL }}
- name: GITHUB_URL
  value: {{ . | quote }}
{{- end }}
{{- with .Values.config.githubAPIURL }}
- name: GITHUB_API_URL
  value: {{ . | quote }}
{{- end }}
{{- with .Values.config.githubOIDCAudience }}
- name: GITHUB_OIDC_AUDIENCE
  value: {{ . | quote }}
{{- end }}
{{- if .Values.config.githubOIDCDeploy }}
- name: GITHUB_OIDC_DEPLOY
  value: "true"
{{- end }}
- name: LISTEN_ADDR
  value: ":{{ .Values.service.port }}"
- name: GITOPS_CLONE_DIR
  value: /var/lib/badil/gitops
- name: GITHUB_PRIVATE_KEY
  valueFrom:
    secretKeyRef:
      name: {{ $secret }}
      key: github-private-key
- name: GITHUB_WEBHOOK_SECRET
  valueFrom:
    secretKeyRef:
      name: {{ $secret }}
      key: github-webhook-secret
- name: BADIL_DEPLOY_TOKEN
  valueFrom:
    secretKeyRef:
      name: {{ $secret }}
      key: deploy-token
      optional: true
- name: GITOPS_REPO_TOKEN
  valueFrom:
    secretKeyRef:
      name: {{ $secret }}
      key: gitops-repo-token
- name: GITOPS_SIGNING_KEY
  valueFrom:
    secretKeyRef:
      name: {{ $secret }}
      key: gitops-signing-key
      optional: true
{{- end -}}

{{/*
Pod securityContext.
*/}}
{{- define "badil.podSecurityContext" -}}
runAsNonRoot: true
runAsUser: 65532
runAsGroup: 65532
seccompProfile:
  type: RuntimeDefault
{{- end -}}

{{/*
Container securityContext.
*/}}
{{- define "badil.containerSecurityContext" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop:
    - ALL
{{- end -}}
