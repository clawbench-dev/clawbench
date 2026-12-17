package model

// SummaryProvider returns the provider bound to the shared AI-summary config
// (voice summaries, next-step recommendation, session titles, /btw).
//
// The binding is mandatory for new configurations: the settings page no longer
// writes an endpoint or key, so the only way to configure the summary model is
// to reference a providers row. A missing row (deleted out from under the
// config) reads as "not configured" rather than falling back to something else.
func (c HelperModelConfig) SummaryProvider() *Provider {
	if c.ProviderID == nil {
		return nil
	}
	return GetProvider(*c.ProviderID)
}

// SummaryConfigured reports whether the summary model has a usable endpoint.
func (c HelperModelConfig) SummaryConfigured() bool {
	_, _, _, ok := c.SummaryEndpoint()
	return ok
}

// SummaryEndpoint resolves the endpoint the summarizer should call.
//
// format is "" when it must be inferred from the URL. ok is false when nothing
// usable is configured — a Gemini provider is deliberately rejected here because
// the summarizer only speaks the OpenAI and Anthropic wire formats.
func (c HelperModelConfig) SummaryEndpoint() (baseURL, key, format string, ok bool) {
	p := c.SummaryProvider()
	if p == nil || p.BaseURL == "" {
		return "", "", "", false
	}
	switch p.Protocol {
	case ProviderProtocolAnthropic:
		return p.BaseURL, p.APIKey, "anthropic", true
	case ProviderProtocolOpenAI:
		return p.BaseURL, p.APIKey, "openai", true
	default:
		return "", "", "", false
	}
}

// SummaryModel returns the model id the summarizer should request.
//
// An explicitly configured model always wins. When it is empty and a provider
// is bound, the provider's own default model is used: Normalized() keeps that
// value inside the provider's model list, so it is one the endpoint serves.
// A model name hardcoded in the summarizer cannot make that promise — it goes
// stale the day the vendor retires it (issue #786: the old Anthropic default
// was retired and every summary failed with 404 not_found_error).
//
// Empty means "no preference"; only then may the caller fall back to its own
// constant — that happens for a provider that curates no model list.
func (c HelperModelConfig) SummaryModel() string {
	if c.Model != "" {
		return c.Model
	}
	if p := c.SummaryProvider(); p != nil {
		return p.DefaultModel
	}
	return ""
}
