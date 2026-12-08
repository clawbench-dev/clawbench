package service

import "clawbench/internal/model"

// Exported shims for the pure helpers, so the external test package can reach
// them without making production code public.

func ClassifyLDAPBindErrorForTest(err error) error { return classifyLDAPBindError(err) }

func OIDCIdentityForTest(cfg model.OIDCAuthConfig, claims map[string]any) *model.EnterpriseIdentity {
	return (&OIDCClient{cfg: cfg}).identityFromClaims(claims)
}

// ParseSTTEnrichmentForTest exposes the model-answer parser: it is the boundary
// that decides whether a reply is usable at all.
func ParseSTTEnrichmentForTest(raw string) (context string, terms []string, err error) {
	out, err := parseSTTEnrichment(raw)
	return out.Context, out.Terms, err
}
