package preview

import "github.com/invopop/jsonschema"

// nameKey is the yaml key of the name of a service entry, a dependency and a dependency chart.
const nameKey = "name"

// repoURLKey is the yaml key of the repo URL of a service entry and a dependency chart.
const repoURLKey = "repoURL"

// JSONSchemaExtend sets the constraints of a service entry that reflection
// does not produce: name, repoURL, branch, imageTag and chart are required,
// imageTag is non-empty, and commitSha and metadata are set together (a
// pinned entry carries both).
func (ServiceEntry) JSONSchemaExtend(s *jsonschema.Schema) {
	s.Required = []string{nameKey, repoURLKey, "branch", "imageTag", "chart"}
	s.DependentRequired = map[string][]string{
		"commitSha": {"metadata"},
		"metadata":  {"commitSha"},
	}
	if p, ok := s.Properties.Get("imageTag"); ok {
		p.MinLength = new(uint64(1))
	}
}

// JSONSchemaExtend requires path, imageTagParam and hostParam, makes every
// string non-empty and valueFiles, when present, a non-empty list.
func (ChartSettings) JSONSchemaExtend(s *jsonschema.Schema) {
	s.Required = []string{"path", "imageTagParam", "hostParam"}
	for _, name := range []string{"path", "imageTagParam", "hostParam"} {
		if p, ok := s.Properties.Get(name); ok {
			p.MinLength = new(uint64(1))
		}
	}
	nonEmptyList(s, "valueFiles")
}

// JSONSchemaExtend makes both fields optional and rejects, in each, the keys
// the preview-apps chart sets on the Namespace (ReservedNamespaceLabels,
// ReservedNamespaceAnnotations). A reserved key maps to the false schema
// rather than to a propertyNames rule, whose failure Helm reports at a random
// location.
func (NamespaceMetadata) JSONSchemaExtend(s *jsonschema.Schema) {
	s.Required = nil
	if p, ok := s.Properties.Get("labels"); ok {
		reserve(p, ReservedNamespaceLabels()...)
	}
	if p, ok := s.Properties.Get("annotations"); ok {
		reserve(p, ReservedNamespaceAnnotations()...)
	}
}

// rfc3339Pattern is the form of an RFC 3339 time: it checks the layout, not
// the ranges, so 2026-02-30T10:00:00Z matches.
const rfc3339Pattern = `^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?(Z|[+-][0-9]{2}:[0-9]{2})$`

// JSONSchemaExtend requires every metadata key and an RFC 3339 created-at and
// updated-at.
func (Metadata) JSONSchemaExtend(s *jsonschema.Schema) {
	s.Required = []string{
		"pr-author", "pr-url", "pr-number", "created-at", "updated-at", "vcs.ref.name", "cicd.pipeline.run.url",
	}
	for _, name := range []string{"created-at", "updated-at"} {
		if p, ok := s.Properties.Get(name); ok {
			p.Pattern = rfc3339Pattern
		}
	}
}

// JSONSchemaExtend requires apiVersion, gitopsRepoURL, services and
// dependencies, rejects other root keys, fixes apiVersion to APIVersion and
// makes gitopsRepoURL non-empty: the published contract of a preview values
// file.
func (Values) JSONSchemaExtend(s *jsonschema.Schema) {
	s.Required = []string{"apiVersion", "gitopsRepoURL", "services", "dependencies"}
	s.AdditionalProperties = jsonschema.FalseSchema
	if p, ok := s.Properties.Get("apiVersion"); ok {
		p.Const = APIVersion
	}
	if p, ok := s.Properties.Get("gitopsRepoURL"); ok {
		p.MinLength = new(uint64(1))
	}
}

// JSONSchemaExtend requires name and chart, makes every string non-empty and
// valueFiles, when present, a non-empty list, and requires host and
// hostParam together. values stays a free-form object.
func (DependencyEntry) JSONSchemaExtend(s *jsonschema.Schema) {
	s.Required = []string{nameKey, "chart"}
	const host, hostParam = "host", "hostParam"
	s.DependentRequired = map[string][]string{
		host:      {hostParam},
		hostParam: {host},
	}
	for _, name := range []string{nameKey, hostParam, host} {
		if p, ok := s.Properties.Get(name); ok {
			p.MinLength = new(uint64(1))
		}
	}
	nonEmptyList(s, "valueFiles")
}

// JSONSchemaExtend requires repoURL and version, non-empty, with repoURL an
// oci:// or https:// URL. name is rejected with an OCIScheme repoURL and
// required otherwise.
func (DependencyChart) JSONSchemaExtend(s *jsonschema.Schema) {
	s.Required = []string{repoURLKey, "version"}
	for _, name := range []string{repoURLKey, nameKey, "version"} {
		if p, ok := s.Properties.Get(name); ok {
			p.MinLength = new(uint64(1))
		}
	}
	if p, ok := s.Properties.Get(repoURLKey); ok {
		p.Pattern = "^(oci|https)://"
	}
	oci := jsonschema.NewProperties()
	oci.Set(repoURLKey, &jsonschema.Schema{Pattern: "^" + OCIScheme})
	noName := jsonschema.NewProperties()
	noName.Set(nameKey, jsonschema.FalseSchema)
	s.If = &jsonschema.Schema{Properties: oci}
	s.Then = &jsonschema.Schema{Properties: noName}
	s.Else = &jsonschema.Schema{Required: []string{nameKey}}
}

// reserve maps each of keys to the false schema in the properties of s, so
// an object with any of them is rejected.
func reserve(s *jsonschema.Schema, keys ...string) {
	s.Properties = jsonschema.NewProperties()
	for _, k := range keys {
		s.Properties.Set(k, jsonschema.FalseSchema)
	}
}

// nonEmptyList makes the list property name of s, when present, a non-empty
// list of non-empty strings.
func nonEmptyList(s *jsonschema.Schema, name string) {
	if p, ok := s.Properties.Get(name); ok && p.Items != nil {
		p.MinItems = new(uint64(1))
		p.Items.MinLength = new(uint64(1))
	}
}
