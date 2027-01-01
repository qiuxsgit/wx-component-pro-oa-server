package officialcontent

import "testing"

func TestMarkdownCodeLanguage(t *testing.T) {
	for _, lang := range []string{"json", ".env", "c++", "c#", "java", "custom-lang"} {
		code := `<pre><code class="language-` + lang + `"><span style="color: #087454">a &lt; b</span>
  x</code></pre>`
		got := sanitizePlatformContent(code)
		if got != code || sanitizePlatformContent(got) != code {
			t.Errorf("lost language, color or whitespace: %q", got)
		}
	}
	raw := `<code class="language-js">1</code><pre class="language-go"><code class="language-a other">2</code><code class="language-">3</code></pre>`
	if got := sanitizePlatformContent(raw); got != "<code>1</code><pre><code>2</code><code>3</code></pre>" {
		t.Errorf("unexpected class retained: %q", got)
	}
}

func TestMarkdownOrderedListStart(t *testing.T) {
	raw := `<ol start="3"><li start="4">a</li></ol><ol start="0"></ol><ul start="2"></ul><ol start="-1"></ol><ol start="3.5"></ol><ol start="1x"></ol>`
	want := `<ol start="3"><li>a</li></ol><ol start="0"></ol><ul></ul><ol></ol><ol></ol><ol></ol>`
	if got := sanitizePlatformContent(raw); got != want {
		t.Errorf("unexpected list numbering: %q", got)
	}
}
