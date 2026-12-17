package secretredact

import (
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRedactPlainValue(t *testing.T) {
	r := NewRegistry()
	r.Register("OPENAI_API_KEY", "sk-1234567890abcdef")
	out := r.Redact("Authorization: Bearer sk-1234567890abcdef")
	assert.Equal(t, "Authorization: Bearer [已隐藏:OPENAI_API_KEY]", out)
	assert.NotContains(t, out, "sk-1234567890abcdef")
}

func TestRedactURLEscapedVariants(t *testing.T) {
	r := NewRegistry()
	value := "p@ss word/with+chars&more"
	r.Register("DB_PASSWORD", value)

	q := url.QueryEscape(value)
	assert.Contains(t, r.Redact("q="+q), "[已隐藏:DB_PASSWORD]")
	p := url.PathEscape(value)
	assert.Contains(t, r.Redact("p="+p), "[已隐藏:DB_PASSWORD]")
	// Lowercase percent-encoding should also be caught.
	assert.Contains(t, r.Redact("q="+strings.ToLower(q)), "[已隐藏:DB_PASSWORD]")
}

func TestRedactJSONEscapedVariants(t *testing.T) {
	r := NewRegistry()
	value := "line1\nline2\"quoted\"\\slash"
	r.Register("MULTI_LINE", value)

	raw, err := json.Marshal(map[string]string{"v": value})
	if err != nil {
		t.Fatal(err)
	}
	out := r.Redact(string(raw))
	assert.Contains(t, out, "[已隐藏:MULTI_LINE]")
	assert.NotContains(t, out, "line2")
}

func TestShortValuesIgnored(t *testing.T) {
	r := NewRegistry()
	r.Register("SHORT", "123456")
	r.Register("ALSO_SHORT", "abc")
	r.Register("EMPTY", "")
	assert.Equal(t, 0, r.Len())
	assert.Equal(t, "value 123456 abc", r.Redact("value 123456 abc"))

	r.Register("JUST_LONG", "1234567")
	assert.Equal(t, 1, r.Len())
	assert.Equal(t, "value [已隐藏:JUST_LONG]", r.Redact("value 1234567"))
}

func TestLongestValueReplacedFirst(t *testing.T) {
	r := NewRegistry()
	r.Register("LONG", "abcdef123456")
	r.Register("PREFIX", "abcdef123")
	out := r.Redact("x=abcdef123456")
	assert.Equal(t, "x=[已隐藏:LONG]", out)
}

func TestMultipleOccurrencesAndMultipleSecrets(t *testing.T) {
	r := NewRegistry()
	r.RegisterAll(map[string]string{
		"KEY_A": "alpha-secret-111",
		"KEY_B": "beta-secret-222",
	})
	out := r.Redact("a=alpha-secret-111 b=beta-secret-222 again=alpha-secret-111")
	assert.Equal(t, "a=[已隐藏:KEY_A] b=[已隐藏:KEY_B] again=[已隐藏:KEY_A]", out)
}

func TestUnregisterClearAndRegisterReplace(t *testing.T) {
	r := NewRegistry()
	r.Register("KEY", "old-secret-value")
	assert.Equal(t, "[已隐藏:KEY]", r.Redact("old-secret-value"))

	r.Register("KEY", "new-secret-value")
	assert.Equal(t, "old-secret-value", r.Redact("old-secret-value"))
	assert.Equal(t, "[已隐藏:KEY]", r.Redact("new-secret-value"))

	r.Register("KEY", "tiny") // replacing with too-short value unregisters it
	assert.Equal(t, 0, r.Len())

	r.Register("KEY", "secret-value-1")
	r.Unregister("KEY")
	assert.Equal(t, 0, r.Len())

	r.Register("KEY", "secret-value-1")
	r.Clear()
	assert.Equal(t, "secret-value-1", r.Redact("secret-value-1"))
}

func TestPackageLevelHelpers(t *testing.T) {
	t.Cleanup(Clear)
	Clear()
	Register("GLOBAL_KEY", "global-secret-123")
	assert.Equal(t, "[已隐藏:GLOBAL_KEY]", Redact("global-secret-123"))
	Unregister("GLOBAL_KEY")
	assert.Equal(t, "global-secret-123", Redact("global-secret-123"))
}

func TestConcurrentRegisterAndRedact(t *testing.T) {
	r := NewRegistry()
	r.Register("BASE", "base-secret-123")
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			r.Register("KEY", "concurrent-secret-"+string(rune('a'+i)))
		}(i)
		go func() {
			defer wg.Done()
			_ = r.Redact("base-secret-123 concurrent-secret-a")
		}()
	}
	wg.Wait()
	assert.NotContains(t, r.Redact("base-secret-123"), "base-secret-123")
}

func TestMaxVariantLen(t *testing.T) {
	r := NewRegistry()
	assert.Equal(t, 0, r.MaxVariantLen())
	value := "a b/c-def"
	r.Register("KEY", value)
	maxLen := r.MaxVariantLen()
	assert.GreaterOrEqual(t, maxLen, len(value))
	assert.Equal(t, len(url.PathEscape(value)), maxLen)
}
