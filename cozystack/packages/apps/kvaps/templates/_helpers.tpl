{{- /* Requests stay at a tenth of the limits for CPU (the Cozystack quota
       rule) and small for memory. */}}
{{- define "kvaps.presets" }}
small:
  site: {requests: {cpu: 50m, memory: 64Mi}, limits: {cpu: 500m, memory: 512Mi}}
  agent: {requests: {cpu: 50m, memory: 96Mi}, limits: {cpu: 500m, memory: 768Mi}}
  guard: {requests: {cpu: 200m, memory: 128Mi}, limits: {cpu: "2", memory: 3Gi}}
medium:
  site: {requests: {cpu: 100m, memory: 96Mi}, limits: {cpu: "1", memory: 512Mi}}
  agent: {requests: {cpu: 100m, memory: 128Mi}, limits: {cpu: "1", memory: 1Gi}}
  guard: {requests: {cpu: 400m, memory: 128Mi}, limits: {cpu: "4", memory: 4Gi}}
large:
  site: {requests: {cpu: 200m, memory: 128Mi}, limits: {cpu: "2", memory: 1Gi}}
  agent: {requests: {cpu: 200m, memory: 256Mi}, limits: {cpu: "2", memory: 2Gi}}
  guard: {requests: {cpu: 800m, memory: 256Mi}, limits: {cpu: "8", memory: 6Gi}}
{{- end }}

{{- define "kvaps.host" -}}
{{- .Values.host | default (printf "%s.%s" .Release.Name (required "_namespace.host is not set: is this a Cozystack tenant namespace?" .Values._namespace.host)) }}
{{- end }}

{{- /* Groups of this tenant and its parents at the "use" level and above,
       as cozy-lib.rbac.subjectsForTenantAndAccessLevel renders them. */}}
{{- define "kvaps.dashboardSubjects" }}
{{- $ns := .Release.Namespace }}
{{- $parts := append (splitList "-" $ns) "" }}
{{- $tenants := list }}
{{- range untilStep 2 (len $parts) 1 }}
{{- $tenants = append $tenants (slice $parts 0 . | join "-") }}
{{- end }}
{{- if ne $ns "tenant-root" }}
{{- $tenants = append $tenants "tenant-root" }}
{{- end }}
{{- range $t := $tenants }}
- kind: ServiceAccount
  name: {{ $t }}
  namespace: {{ $t }}
{{- range $l := list "use" "admin" "super-admin" }}
- kind: Group
  name: {{ $t }}-{{ $l }}
  apiGroup: rbac.authorization.k8s.io
{{- end }}
{{- end }}
{{- end }}
