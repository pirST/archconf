package config

import (
	"bytes"
	"context"
	"errors"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/pirST/archconf"
)

type xmlTestPort int

func runXMLTest(t *testing.T) (string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v\nstdout:\n%s\nstderr:\n%s", err, out.String(), errOut.String())
	}
	return out.String(), errOut.String()
}

func expectXMLRunError(t *testing.T, want string) error {
	t.Helper()
	var out, errOut bytes.Buffer
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut})
	if err == nil {
		t.Fatalf("Run() succeeded, want error containing %q\nstdout:\n%s", want, out.String())
	}
	if want != "" && !strings.Contains(err.Error(), want) {
		t.Fatalf("Run() error = %v, want substring %q", err, want)
	}
	return err
}

func checkXMLFile(t *testing.T, path, want string) {
	t.Helper()
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file:\n%q\nwant:\n%q", got, want)
	}
}

func checkXMLFileMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file %s should not exist, stat error: %v", path, err)
	}
}

func TestXMLNewFileAndIdempotency(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("new.xml")
	configure := func() {
		XML(path, WithRootElement("config")).
			Ensure("version", 2, AtEnd()).
			Section("servers", "server").Ensure("@host", "localhost", AtEnd()).
			Section("servers", "server").Ensure("port", 8080, AtEnd()).
			Section("tags", "tag").Index(0).EnsureValue("alpha").
			Section("tags", "tag").Index(1).EnsureValue("beta")
	}
	configure()
	out, _ := runXMLTest(t)
	want := `<?xml version="1.0" encoding="UTF-8"?>
<config>
  <version>2</version>
  <servers>
    <server host="localhost">
      <port>8080</port>
    </server>
  </servers>
  <tags>
    <tag>alpha</tag>
    <tag>beta</tag>
  </tags>
</config>
`
	checkXMLFile(t, path, want)
	for _, s := range []string{"Configuration file (XML):", "Update complete."} {
		if !strings.Contains(out, s) {
			t.Errorf("stdout missing %q:\n%s", s, out)
		}
	}

	// Second run is a no-op.
	resetConfigQueue(t)
	configure()
	out, _ = runXMLTest(t)
	if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second stdout = %q", out)
	}
	checkXMLFile(t, path, want)
}

func TestXMLNewFileRequiresRootElement(t *testing.T) {
	t.Run("missing root name", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("missing-root.xml")
		XML(path).Ensure("a", "v")
		err := expectXMLRunError(t, "WithRootElement")
		if !strings.Contains(err.Error(), "root element name") {
			t.Fatalf("Run() error = %v, want root element name hint", err)
		}
		checkXMLFileMissing(t, path)
	})

	t.Run("invalid root name", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("bad-root.xml")
		XML(path, WithRootElement("bad name")).Ensure("a", "v")
		expectXMLRunError(t, "root element name")
		checkXMLFileMissing(t, path)
	})

	t.Run("root attributes only", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("root-attr.xml")
		XML(path, WithRootElement("root")).Ensure("@version", 1)
		runXMLTest(t)
		checkXMLFile(t, path, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<root version=\"1\"/>\n")
	})

	t.Run("root text", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("root-text.xml")
		XML(path, WithRootElement("root")).
			Ensure("#text", "hello").
			Ensure("@lang", "en")
		runXMLTest(t)
		checkXMLFile(t, path, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<root lang=\"en\">hello</root>\n")
	})

	t.Run("root empty text still creates the file", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("root-empty-text.xml")
		XML(path, WithRootElement("root")).Ensure("#text", "")
		runXMLTest(t)
		checkXMLFile(t, path, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<root/>\n")
	})

	t.Run("root attribute and child", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("root-attr-child.xml")
		XML(path, WithRootElement("root")).
			Ensure("version", 1).
			Ensure("@schema", "v1")
		runXMLTest(t)
		checkXMLFile(t, path, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<root schema=\"v1\">\n  <version>1</version>\n</root>\n")
	})

	t.Run("remove only does not create a file", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("remove-only.xml")
		XML(path).Remove("a").Section("b").RemoveValue("x").Section("c").Truncate(0)
		out, _ := runXMLTest(t)
		if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
			t.Fatalf("stdout = %q", out)
		}
		checkXMLFileMissing(t, path)
	})
}

func TestXMLUpdateInsertPositionsAndComments(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("edit.xml")
	writeTestFile(t, path, `<?xml version="1.0" encoding="UTF-8"?>
<!-- header comment -->
<config>
  <!-- servers comment -->
  <servers>
    <server host="old" port="80">
      <name>alpha</name>
      <enabled>false</enabled>
    </server>
  </servers>
  <other>keep</other>
  <empty/>
</config>
`)
	configure := func() {
		XML(path).
			Ensure("first", "1", AtBeginning()).
			Ensure("last", "2", AtEnd()).
			Section("servers", "server").Ensure("@host", "new").
			Section("servers", "server").Ensure("enabled", true).
			Section("servers", "server").Ensure("added", "x", AtBeginning()).
			Section("servers", "server").Ensure("tail", 9, AtEnd()).
			Section("empty").Ensure("child", "v")
	}
	configure()
	runXMLTest(t)
	want := `<?xml version="1.0" encoding="UTF-8"?>
<!-- header comment -->
<config>
  <first>1</first>
  <!-- servers comment -->
  <servers>
    <server host="new" port="80">
      <added>x</added>
      <name>alpha</name>
      <enabled>true</enabled>
      <tail>9</tail>
    </server>
  </servers>
  <other>keep</other>
  <empty>
    <child>v</child>
  </empty>
  <last>2</last>
</config>
`
	checkXMLFile(t, path, want)

	resetConfigQueue(t)
	configure()
	out, _ := runXMLTest(t)
	if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second stdout = %q", out)
	}
	checkXMLFile(t, path, want)
}

func TestXMLPositionsAroundComments(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("comments-pos.xml")
	writeTestFile(t, path, `<root>
  <!-- leading -->
  <a>1</a>
  <b>2</b>
  <!-- trailing -->
</root>
`)
	XML(path).
		Ensure("begin", "x", AtBeginning()).
		Ensure("end", "y", AtEnd())
	runXMLTest(t)
	want := `<root>
  <begin>x</begin>
  <!-- leading -->
  <a>1</a>
  <b>2</b>
  <end>y</end>
  <!-- trailing -->
</root>
`
	checkXMLFile(t, path, want)
}

func TestXMLAttributes(t *testing.T) {
	t.Run("update append only-if-missing", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("attrs.xml")
		writeTestFile(t, path, "<root a='1' b=\"2\" c=\"3\"/>\n")
		XML(path).
			Ensure("@a", "x").
			Ensure("@b", "2").
			Ensure("@d", "4").
			Ensure("@c", "3", OnlyIfMissing()).
			Ensure("@new", "value", OnlyIfMissing())
		runXMLTest(t)
		checkXMLFile(t, path, "<root a='x' b=\"2\" c=\"3\" d=\"4\" new=\"value\"/>\n")

		// OnlyIfMissing leaves existing attributes untouched.
		resetConfigQueue(t)
		XML(path).
			Ensure("@a", "changed", OnlyIfMissing()).
			Ensure("@new", "changed", OnlyIfMissing())
		out, _ := runXMLTest(t)
		if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
			t.Fatalf("second stdout = %q", out)
		}
		checkXMLFile(t, path, "<root a='x' b=\"2\" c=\"3\" d=\"4\" new=\"value\"/>\n")
	})

	t.Run("escaping and round trip", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("attr-escape.xml")
		writeTestFile(t, path, "<root/>\n")
		value := "a \"b\" <c> & d\te\nf\rg"
		configure := func() {
			XML(path).Ensure("@q", value)
		}
		configure()
		runXMLTest(t)
		want := "<root q=\"a &quot;b&quot; &lt;c&gt; &amp; d&#9;e&#10;f&#13;g\"/>\n"
		checkXMLFile(t, path, want)

		// The escaped value decodes to the same scalar, so a second run is a no-op.
		resetConfigQueue(t)
		configure()
		out, _ := runXMLTest(t)
		if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
			t.Fatalf("second stdout = %q", out)
		}
		checkXMLFile(t, path, want)
	})

	t.Run("attribute normalization", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("attr-normalize.xml")
		writeTestFile(t, path, "<root x=\"a&#10;b\" y=\"p q\" z=\"a&#9;b\"/>\n")
		XML(path).
			Ensure("@x", "a\nb").
			Ensure("@y", "p\nq").
			Ensure("@z", "a\tb")
		runXMLTest(t)
		checkXMLFile(t, path, "<root x=\"a&#10;b\" y=\"p&#10;q\" z=\"a&#9;b\"/>\n")
	})

	t.Run("remove", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("attr-remove.xml")
		writeTestFile(t, path, `<root a='1' b="2" c="3">
  <child x="1" y="2"/>
  <other z="9"/>
</root>
`)
		configure := func() {
			XML(path).
				Remove("@b").
				Section("child").Remove("@x").
				Section("child").Remove("@missing")
		}
		configure()
		runXMLTest(t)
		want := `<root a='1' c="3">
  <child y="2"/>
  <other z="9"/>
</root>
`
		checkXMLFile(t, path, want)

		resetConfigQueue(t)
		configure()
		out, _ := runXMLTest(t)
		if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
			t.Fatalf("second stdout = %q", out)
		}
		checkXMLFile(t, path, want)
	})

	t.Run("root attributes", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("root-attrs.xml")
		writeTestFile(t, path, `<root a="1">text<!-- c --></root>
`)
		XML(path).
			Ensure("@a", "2").
			Ensure("@b", "3").
			Ensure("#text", "new")
		runXMLTest(t)
		checkXMLFile(t, path, `<root a="2" b="3">new<!-- c --></root>
`)

		resetConfigQueue(t)
		XML(path).
			Remove("@a").
			Remove("#text")
		runXMLTest(t)
		checkXMLFile(t, path, `<root b="3"><!-- c --></root>
`)
	})
}

func TestXMLTextUpdateAndCDATA(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("text.xml")
	writeTestFile(t, path, `<root>
  <a>old &amp; value</a>
  <b><![CDATA[<raw> & stuff]]></b>
  <c>text <!-- keep -->more</c>
  <d attr="keep"/><!-- trailing -->
  <e>old &amp; value</e>
</root>
`)
	configure := func() {
		XML(path).
			Section("a").Ensure("#text", "new & value").
			Section("b").Ensure("#text", "<new> & raw").
			Section("c").Ensure("#text", "replaced").
			Section("d").Ensure("#text", "hello").
			Section("e").Ensure("#text", "old & value")
	}
	configure()
	runXMLTest(t)
	want := `<root>
  <a>new &amp; value</a>
  <b><![CDATA[<new> & raw]]></b>
  <c>replaced<!-- keep --></c>
  <d attr="keep">hello</d><!-- trailing -->
  <e>old &amp; value</e>
</root>
`
	checkXMLFile(t, path, want)

	resetConfigQueue(t)
	configure()
	out, _ := runXMLTest(t)
	if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second stdout = %q", out)
	}
	checkXMLFile(t, path, want)
}

func TestXMLTextEdgeCases(t *testing.T) {
	t.Run("CDATA with closing marker and CR", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("text-cdata.xml")
		writeTestFile(t, path, `<root>
  <a><![CDATA[old]]></a>
  <b>old</b>
  <c></c>
  <d>   </d>
</root>
`)
		XML(path).
			Section("a").EnsureValue("x]]>y").
			Section("b").EnsureValue("a\rb").
			Section("c").Ensure("#text", "v").
			Section("d").Ensure("#text", "")
		runXMLTest(t)
		want := `<root>
  <a><![CDATA[x]]]]><![CDATA[>y]]></a>
  <b>a&#13;b</b>
  <c>v</c>
  <d></d>
</root>
`
		checkXMLFile(t, path, want)

		// A second run must not detect any change.
		resetConfigQueue(t)
		XML(path).
			Section("a").EnsureValue("x]]>y").
			Section("b").EnsureValue("a\rb").
			Section("c").Ensure("#text", "v").
			Section("d").Ensure("#text", "")
		out, _ := runXMLTest(t)
		if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
			t.Fatalf("second stdout = %q", out)
		}
		checkXMLFile(t, path, want)
	})

	t.Run("comment only element gets text inserted", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("text-comment.xml")
		writeTestFile(t, path, `<root><a><!-- c --></a><b attr="k"/></root>
`)
		XML(path).
			Section("a").Ensure("#text", "v").
			Section("b").Ensure("#text", "w")
		runXMLTest(t)
		checkXMLFile(t, path, `<root><a>v<!-- c --></a><b attr="k">w</b></root>
`)
	})

	t.Run("child elements prevent text ensure", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("text-children.xml")
		original := "<root><a><b>1</b></a></root>\n"
		writeTestFile(t, path, original)

		XML(path).Section("a").Ensure("#text", "x")
		expectXMLRunError(t, "child elements")
		checkXMLFile(t, path, original)

		resetConfigQueue(t)
		XML(path).Section("a").EnsureValue("x")
		expectXMLRunError(t, "child elements")
		checkXMLFile(t, path, original)

		// OnlyIfMissing skips before the child-element check.
		resetConfigQueue(t)
		XML(path).Section("a").Ensure("#text", "x", OnlyIfMissing())
		out, _ := runXMLTest(t)
		if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
			t.Fatalf("stdout = %q", out)
		}
		checkXMLFile(t, path, original)
	})
}

func TestXMLRemoveText(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("remove-text.xml")
	writeTestFile(t, path, `<root>
  <a>old<!-- c --><b>1</b>tail</a>
  <b><![CDATA[x]]></b>
  <c/>
</root>
`)
	configure := func() {
		XML(path).
			Section("a").Remove("#text").
			Section("b").Remove("#text").
			Section("c").Remove("#text").
			Section("missing").Remove("#text")
	}
	configure()
	runXMLTest(t)
	want := `<root>
  <a><!-- c --><b>1</b></a>
  <b></b>
  <c/>
</root>
`
	checkXMLFile(t, path, want)

	resetConfigQueue(t)
	configure()
	out, _ := runXMLTest(t)
	if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second stdout = %q", out)
	}
	checkXMLFile(t, path, want)
}

func TestXMLRepeatedElementsAndIndexes(t *testing.T) {
	t.Run("update append and attribute on indexed element", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("repeated.xml")
		writeTestFile(t, path, `<root>
  <arg>one</arg>
  <arg>two</arg>
</root>
`)
		configure := func() {
			XML(path).
				Section("arg").Index(0).EnsureValue("ONE").
				Section("arg").Index(1).EnsureValue("TWO").
				Section("arg").Index(2).EnsureValue("three").
				Section("arg").Index(2).Ensure("@flag", "yes")
		}
		configure()
		runXMLTest(t)
		want := `<root>
  <arg>ONE</arg>
  <arg>TWO</arg>
  <arg flag="yes">three</arg>
</root>
`
		checkXMLFile(t, path, want)

		resetConfigQueue(t)
		configure()
		out, _ := runXMLTest(t)
		if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
			t.Fatalf("second stdout = %q", out)
		}
		checkXMLFile(t, path, want)
	})

	t.Run("out of range and require section", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("range.xml")
		original := `<root>
  <arg>one</arg>
  <arg>two</arg>
</root>
`
		writeTestFile(t, path, original)

		XML(path).Section("arg").Index(3).EnsureValue("x")
		expectXMLRunError(t, "out of range")
		checkXMLFile(t, path, original)

		resetConfigQueue(t)
		XML(path).Section("arg").Index(2).EnsureValue("x", RequireSection())
		expectXMLRunError(t, "RequireSection")
		checkXMLFile(t, path, original)

		// An index equal to the count appends a new element when allowed.
		resetConfigQueue(t)
		XML(path).Section("arg").Index(2).Ensure("x", "v")
		runXMLTest(t)
		want := `<root>
  <arg>one</arg>
  <arg>two</arg>
  <arg>
    <x>v</x>
  </arg>
</root>
`
		checkXMLFile(t, path, want)
	})

	t.Run("new repeated set only allows index zero", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("new-set.xml")
		original := "<root><other/></root>\n"
		writeTestFile(t, path, original)

		XML(path).Section("new").Index(1).EnsureValue("x")
		expectXMLRunError(t, "out of range")
		checkXMLFile(t, path, original)

		resetConfigQueue(t)
		XML(path).Section("new").Index(0).EnsureValue("x")
		runXMLTest(t)
		checkXMLFile(t, path, "<root><other/><new>x</new></root>\n")
	})

	t.Run("object arrays with child after index and container index", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("objects.xml")
		writeTestFile(t, path, `<root>
  <servers>
    <server><host>a</host></server>
    <server><host>b</host></server>
  </servers>
</root>
`)
		configure := func() {
			XML(path).
				Section("servers").Index(0).Child("server").Index(0).Child("host").EnsureValue("new-a").
				Section("servers").Index(0).Child("server").Index(1).Child("port").EnsureValue(8080)
		}
		configure()
		runXMLTest(t)
		want := `<root>
  <servers>
    <server><host>new-a</host></server>
    <server><host>b</host><port>8080</port></server>
  </servers>
</root>
`
		checkXMLFile(t, path, want)

		resetConfigQueue(t)
		configure()
		out, _ := runXMLTest(t)
		if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
			t.Fatalf("second stdout = %q", out)
		}
		checkXMLFile(t, path, want)
	})

	t.Run("first repeated match and only if missing", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("first-match.xml")
		writeTestFile(t, path, "<root><item>a</item><item>b</item></root>\n")
		XML(path).
			Section("item").EnsureValue("updated").
			Section("item").Index(1).EnsureValue("skipped", OnlyIfMissing())
		runXMLTest(t)
		checkXMLFile(t, path, "<root><item>updated</item><item>b</item></root>\n")
	})
}

func TestXMLRemove(t *testing.T) {
	t.Run("keys sections and comments", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("remove.xml")
		writeTestFile(t, path, `<root>
  <!-- top comment -->
  <a>1</a>
  <b>x</b>
  <b>y</b>
  <group>
    <item code="1"/>
    <item code="2"/>
  </group>
  <!-- trailing comment -->
  <inline><c>1</c><d>2</d></inline>
</root>
`)
		configure := func() {
			XML(path).
				Remove("a").
				Remove("b").
				Section("group").Remove("item").
				Section("group").Remove("missing").
				Section("inline").Remove("c").
				Section("missing").Remove("x")
		}
		configure()
		runXMLTest(t)
		want := `<root>
  <!-- top comment -->
  <group>
  </group>
  <!-- trailing comment -->
  <inline><d>2</d></inline>
</root>
`
		checkXMLFile(t, path, want)

		resetConfigQueue(t)
		configure()
		out, _ := runXMLTest(t)
		if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
			t.Fatalf("second stdout = %q", out)
		}
		checkXMLFile(t, path, want)
	})

	t.Run("section with children", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("remove-section.xml")
		writeTestFile(t, path, `<root>
  <a>
    <x>1</x>
  </a>
  <!-- keep -->
  <b>2</b>
</root>
`)
		XML(path).Section("a").Remove()
		runXMLTest(t)
		checkXMLFile(t, path, `<root>
  <!-- keep -->
  <b>2</b>
</root>
`)
	})

	t.Run("inline element and comments", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("remove-inline.xml")
		writeTestFile(t, path, "<root><a>1</a><!-- keep --><b>2</b></root>\n")
		XML(path).Remove("a")
		runXMLTest(t)
		checkXMLFile(t, path, "<root><!-- keep --><b>2</b></root>\n")
	})

	t.Run("all repeated siblings", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("remove-all.xml")
		writeTestFile(t, path, "<root><a>1</a><a>2</a></root>\n")
		XML(path).Remove("a")
		runXMLTest(t)
		checkXMLFile(t, path, "<root></root>\n")
	})

	t.Run("missing is a no-op and root is rejected", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("remove-errors.xml")
		original := "<root><arg>1</arg><arg>2</arg></root>\n"
		writeTestFile(t, path, original)

		XML(path).Section("missing").Remove()
		out, _ := runXMLTest(t)
		if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
			t.Fatalf("stdout = %q", out)
		}
		checkXMLFile(t, path, original)

		resetConfigQueue(t)
		XML(path).Remove()
		expectXMLRunError(t, "cannot remove the file root")
		checkXMLFile(t, path, original)

		resetConfigQueue(t)
		XML(path).Section("arg").Index(0).Remove()
		expectXMLRunError(t, "removing an array element by index")
		checkXMLFile(t, path, original)
	})
}

func TestXMLRemoveValue(t *testing.T) {
	t.Run("repeated text elements", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("remove-value.xml")
		writeTestFile(t, path, `<root>
  <arg>--verbose</arg>
  <arg>--debug</arg>
  <arg>file.txt</arg>
  <arg><nested>--debug</nested></arg>
  <arg>--debug</arg>
</root>
`)
		configure := func() {
			XML(path).Section("arg").RemoveValue("--debug")
		}
		configure()
		runXMLTest(t)
		want := `<root>
  <arg>--verbose</arg>
  <arg>file.txt</arg>
  <arg><nested>--debug</nested></arg>
</root>
`
		checkXMLFile(t, path, want)

		resetConfigQueue(t)
		configure()
		out, _ := runXMLTest(t)
		if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
			t.Fatalf("second stdout = %q", out)
		}
		checkXMLFile(t, path, want)
	})

	t.Run("scalar representation", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("remove-value-num.xml")
		writeTestFile(t, path, `<root>
  <n>1</n>
  <n>2</n>
  <n>1</n>
  <flag>true</flag>
  <flag>false</flag>
</root>
`)
		XML(path).
			Section("n").RemoveValue(1).
			Section("flag").RemoveValue(true)
		runXMLTest(t)
		checkXMLFile(t, path, `<root>
  <n>2</n>
  <flag>false</flag>
</root>
`)
	})

	t.Run("empty text and missing target", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("remove-value-empty.xml")
		writeTestFile(t, path, "<root><e/><e>x</e></root>\n")
		XML(path).Section("e").RemoveValue("")
		runXMLTest(t)
		checkXMLFile(t, path, "<root><e>x</e></root>\n")

		resetConfigQueue(t)
		XML(path).Section("missing").RemoveValue("x")
		out, _ := runXMLTest(t)
		if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
			t.Fatalf("stdout = %q", out)
		}
		checkXMLFile(t, path, "<root><e>x</e></root>\n")
	})
}

func TestXMLTruncate(t *testing.T) {
	t.Run("truncate and zero", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("truncate.xml")
		writeTestFile(t, path, `<root>
  <arg>1</arg>
  <arg>2</arg>
  <arg>3</arg>
  <arg>4</arg>
</root>
`)
		configure := func() {
			XML(path).Section("arg").Truncate(2)
		}
		configure()
		runXMLTest(t)
		want := `<root>
  <arg>1</arg>
  <arg>2</arg>
</root>
`
		checkXMLFile(t, path, want)

		resetConfigQueue(t)
		configure()
		out, _ := runXMLTest(t)
		if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
			t.Fatalf("second stdout = %q", out)
		}
		checkXMLFile(t, path, want)

		resetConfigQueue(t)
		XML(path).Section("arg").Truncate(0)
		runXMLTest(t)
		checkXMLFile(t, path, `<root>
</root>
`)
	})

	t.Run("missing target is a no-op", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("truncate-missing.xml")
		original := "<root><a>1</a></root>\n"
		writeTestFile(t, path, original)
		XML(path).Section("missing").Truncate(1)
		out, _ := runXMLTest(t)
		if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
			t.Fatalf("stdout = %q", out)
		}
		checkXMLFile(t, path, original)
	})

	t.Run("per parent repeated path", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("truncate-groups.xml")
		writeTestFile(t, path, `<root>
  <group>
    <arg>1</arg>
    <arg>2</arg>
  </group>
  <group>
    <arg>3</arg>
    <arg>4</arg>
  </group>
</root>
`)
		XML(path).Section("group", "arg").Truncate(1)
		runXMLTest(t)
		checkXMLFile(t, path, `<root>
  <group>
    <arg>1</arg>
  </group>
  <group>
    <arg>3</arg>
  </group>
</root>
`)
	})
}

func TestXMLOnlyIfMissingAndRequireSection(t *testing.T) {
	t.Run("only if missing", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("only-if-missing.xml")
		writeTestFile(t, path, `<root>
  <a>old</a>
  <b/>
</root>
`)
		XML(path).
			Section("a").EnsureValue("new", OnlyIfMissing()).
			Section("a").Ensure("#text", "new", OnlyIfMissing()).
			Section("missing").EnsureValue("new", OnlyIfMissing()).
			Section("missing").Ensure("#text", "other", OnlyIfMissing()).
			Section("b").Ensure("@x", "1", OnlyIfMissing()).
			Section("c").Ensure("@y", "1", OnlyIfMissing())
		runXMLTest(t)
		checkXMLFile(t, path, `<root>
  <a>old</a>
  <b x="1"/>
  <missing>new</missing>
  <c y="1"/>
</root>
`)
	})

	t.Run("require section missing targets", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("require-missing.xml")
		original := `<root>
  <a>old</a>
</root>
`
		writeTestFile(t, path, original)
		cases := []struct {
			name string
			cfg  func()
		}{
			{"ensure element", func() { XML(path).Section("missing").Ensure("k", "v", RequireSection()) }},
			{"ensure attribute", func() { XML(path).Section("missing").Ensure("@x", "v", RequireSection()) }},
			{"ensure text", func() { XML(path).Section("missing").Ensure("#text", "v", RequireSection()) }},
			{"ensure value", func() { XML(path).Section("missing").EnsureValue("v", RequireSection()) }},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				resetConfigQueue(t)
				tc.cfg()
				expectXMLRunError(t, "RequireSection")
				checkXMLFile(t, path, original)
			})
		}
	})

	t.Run("require section existing targets", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("require-existing.xml")
		writeTestFile(t, path, `<root>
  <a>
    <x>1</x>
  </a>
  <b>old</b>
</root>
`)
		XML(path).
			Section("a").Ensure("k", "v", RequireSection()).
			Section("a").Ensure("@y", "2", RequireSection()).
			Section("b").Ensure("#text", "new", RequireSection()).
			Section("b").EnsureValue("new2", RequireSection())
		runXMLTest(t)
		checkXMLFile(t, path, `<root>
  <a y="2">
    <x>1</x>
    <k>v</k>
  </a>
  <b>new2</b>
</root>
`)
	})
}

func TestXMLInvalidExistingDocuments(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"mismatched tags", `<root><a></root>`, "mismatched closing tag"},
		{"unclosed element", `<root><a>`, "unclosed element"},
		{"multiple roots", `<a/><b/>`, "multiple root elements"},
		{"duplicate attribute", `<root a="1" a="2"/>`, "duplicate attribute"},
		{"unquoted attribute", `<root a=1/>`, "must be quoted"},
		{"unescaped angle bracket", `<root a="<"/>`, "unescaped '<'"},
		{"invalid comment", `<root><!-- a -- b --></root>`, "--"},
		{"invalid entity", `<root>&nbsp;</root>`, "unsupported entity reference"},
		{"entity without semicolon", `<root>&amp</root>`, "entity reference"},
		{"no root element", `<!-- only a comment -->`, "no root element"},
		{"declaration only", `<?xml version="1.0"?>`, "no root element"},
		{"declaration not at start", ` <!-- c --><?xml version="1.0"?><root/>`, "very start"},
		{"incomplete declaration", `<?xml?><root/>`, "version"},
		{"unknown declaration attribute", `<?xml version="1.0" encoding="UTF-8" foo="bar"?><root/>`, "unknown XML declaration attribute"},
		{"DOCTYPE after root", `<root/><!DOCTYPE root>`, "DOCTYPE must appear before"},
		{"encoding not UTF-8", `<?xml version="1.0" encoding="ISO-8859-1"?><root/>`, "UTF-8"},
		{"XML version 1.1", `<?xml version="1.1"?><root/>`, "1.1"},
		{"custom entity reference", `<!DOCTYPE root [<!ENTITY foo "bar">]><root>&foo;</root>`, "unsupported entity reference"},
		{"unclosed CDATA", `<root><![CDATA[x]></root>`, "unclosed CDATA"},
		{"CDATA end in text", `<root>]]></root>`, "]]>"},
		{"invalid element name", `<1root/>`, "invalid element name"},
		{"invalid attribute name", `<root 1a="x"/>`, "invalid attribute name"},
		{"attributes without whitespace", `<root a="1"b="2"/>`, "separated by whitespace"},
		{"text outside root", `<root/>junk`, "outside the root element"},
		{"text outside root before element", `<root/>text<other/>`, "outside the root element"},
		{"raw ampersand", `<root>a & b</root>`, "entity reference"},
		{"uppercase x character reference", `<root>&#X41;</root>`, "invalid character reference"},
		{"invalid UTF-8", "<root>\xff</root>", "valid UTF-8"},
		{"multiple DOCTYPE", `<!DOCTYPE root><!DOCTYPE root><root/>`, "multiple DOCTYPE"},
		{"markup declaration inside root", `<root><!ELEMENT a EMPTY></root>`, "not allowed inside"},
		{"invalid character", "<root>\x01</root>", "invalid character"},
		{"invalid end tag", `<root></ root>`, "invalid end tag"},
		{"empty document with CDATA", `<![CDATA[x]]>`, "outside the root element"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct := setupConfigTest(t)
			path := ct.path("invalid.xml")
			writeTestFile(t, path, tc.content)
			XML(path).Ensure("x", "1")
			err := expectXMLRunError(t, "invalid XML")
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Run() error = %v, want substring %q", err, tc.want)
			}
			checkXMLFile(t, path, tc.content)
		})
	}
}

func TestXMLInvalidValues(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  string
	}{
		{"nil", nil, "scalars"},
		{"map", map[string]any{"a": 1}, "unsupported XML value type"},
		{"slice", []any{1, 2}, "unsupported XML value type"},
		{"struct", struct{ A int }{1}, "unsupported XML value type"},
		{"channel", make(chan int), "unsupported XML value type"},
		{"complex", complex(1, 2), "unsupported XML value type"},
		{"NaN", math.NaN(), "finite numbers"},
		{"positive infinity", math.Inf(1), "finite numbers"},
		{"negative infinity", math.Inf(-1), "finite numbers"},
		{"control character", "a\x01b", "not allowed in XML"},
		{"invalid UTF-8", "a\xffb", "valid UTF-8"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct := setupConfigTest(t)
			path := ct.path("bad-value.xml")
			XML(path, WithRootElement("root")).Ensure("a", tc.value)
			err := expectXMLRunError(t, tc.want)
			if !strings.Contains(err.Error(), "XML") && !strings.Contains(err.Error(), "value") {
				t.Fatalf("Run() error = %v, want an XML value error", err)
			}
			checkXMLFileMissing(t, path)
		})
	}

	t.Run("composite value for attribute", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("bad-attr-value.xml")
		XML(path, WithRootElement("root")).Section("a").Ensure("@x", map[string]any{"k": "v"})
		expectXMLRunError(t, "unsupported XML value type")
		checkXMLFileMissing(t, path)
	})

	t.Run("composite value for text", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("bad-text-value.xml")
		XML(path, WithRootElement("root")).Section("a").Ensure("#text", []any{1})
		expectXMLRunError(t, "unsupported XML value type")
		checkXMLFileMissing(t, path)
	})
}

func TestXMLInvalidPaths(t *testing.T) {
	cases := []struct {
		name string
		cfg  func(path string)
		want string
	}{
		{"invalid element name", func(p string) { XML(p, WithRootElement("root")).Ensure("bad name", 1) }, "invalid XML element name"},
		{"invalid attribute name", func(p string) { XML(p, WithRootElement("root")).Ensure("@bad name", 1) }, "invalid XML attribute name"},
		{"empty attribute name", func(p string) { XML(p, WithRootElement("root")).Ensure("@", 1) }, "attribute name is empty"},
		{"attribute not final", func(p string) { XML(p, WithRootElement("root")).Section("@x").Ensure("y", 1) }, "must be the last path segment"},
		{"text not final", func(p string) { XML(p, WithRootElement("root")).Section("#text").Ensure("y", 1) }, "must be the last path segment"},
		{"index first", func(p string) { XML(p, WithRootElement("root")).Index(0).Ensure("a", 1) }, "must follow an element name"},
		{"index after index", func(p string) {
			XML(p, WithRootElement("root")).Section("a").Index(0).Index(1).Ensure("b", 1)
		}, "must follow an element name"},
		{"negative index", func(p string) { XML(p, WithRootElement("root")).Section("a").Index(-1).Ensure("b", 1) }, "non-negative"},
		{"ensure value on attribute", func(p string) { XML(p, WithRootElement("root")).Section("a", "@x").EnsureValue("v") }, "EnsureValue targets an element"},
		{"ensure value on text", func(p string) { XML(p, WithRootElement("root")).Section("a", "#text").EnsureValue("v") }, "EnsureValue targets an element"},
		{"remove value on attribute", func(p string) { XML(p, WithRootElement("root")).Section("a", "@x").RemoveValue("v") }, "not an attribute"},
		{"remove value on text", func(p string) { XML(p, WithRootElement("root")).Section("a", "#text").RemoveValue("v") }, "not #text"},
		{"remove value on index", func(p string) { XML(p, WithRootElement("root")).Section("a").Index(0).RemoveValue("v") }, "not an index"},
		{"truncate on attribute", func(p string) { XML(p, WithRootElement("root")).Section("a", "@x").Truncate(1) }, "not an attribute"},
		{"truncate on text", func(p string) { XML(p, WithRootElement("root")).Section("a", "#text").Truncate(1) }, "not #text"},
		{"truncate on index", func(p string) { XML(p, WithRootElement("root")).Section("a").Index(0).Truncate(1) }, "not an index"},
		{"invalid root name", func(p string) { XML(p, WithRootElement("bad name")).Ensure("a", 1) }, "root element name"},
		{"invalid root name starting with digit", func(p string) { XML(p, WithRootElement("1bad")).Ensure("a", 1) }, "root element name"},
		{"remove root", func(p string) { XML(p, WithRootElement("root")).Remove() }, "cannot remove the file root"},
		{"remove with attribute path", func(p string) { XML(p, WithRootElement("root")).Section("a", "@x").Remove() }, "Remove() requires an element path"},
		{"remove with text path", func(p string) { XML(p, WithRootElement("root")).Section("a", "#text").Remove() }, "Remove() requires an element path"},
		{"remove element by index", func(p string) { XML(p, WithRootElement("root")).Section("a").Index(0).Remove() }, "removing an array element by index"},
		{"remove value without target", func(p string) { XML(p, WithRootElement("root")).RemoveValue("v") }, "requires a target path"},
		{"truncate negative", func(p string) { XML(p, WithRootElement("root")).Section("a").Truncate(-1) }, "non-negative"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct := setupConfigTest(t)
			path := ct.path("bad-path.xml")
			tc.cfg(path)
			expectXMLRunError(t, tc.want)
			checkXMLFileMissing(t, path)
		})
	}

	t.Run("duplicate entries", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("duplicate.xml")
		XML(path, WithRootElement("root")).Ensure("a", 1)
		XML(path, WithRootElement("root")).Ensure("a", 2)
		expectXMLRunError(t, "duplicate entry")
		checkXMLFileMissing(t, path)
	})
}

func TestXMLPreservesDeclarationDOCTYPECommentsPIsCDATAAndNamespaces(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("preserve.xml")
	writeTestFile(t, path, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE config [
  <!ENTITY unused "value">
]>
<?xml-stylesheet type="text/xsl" href="style.xsl"?>
<!-- header -->
<cfg:config xmlns:cfg="urn:example" version="1">
  <!-- keep me -->
  <cfg:item id='a'>one &amp; two</cfg:item>
  <raw><![CDATA[<not-xml> & "quoted"]]></raw>
  <ns:other xmlns:ns="urn:ns">text</ns:other>
</cfg:config>
`)
	configure := func() {
		XML(path).
			Section("cfg:item").Ensure("@id", "b").
			Section("cfg:item").EnsureValue("three & four").
			Section("raw").EnsureValue("<new> & \"quoted\">").
			Section("ns:other").EnsureValue("updated").
			Section("cfg:item").Index(1).EnsureValue("added")
	}
	configure()
	runXMLTest(t)
	want := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE config [
  <!ENTITY unused "value">
]>
<?xml-stylesheet type="text/xsl" href="style.xsl"?>
<!-- header -->
<cfg:config xmlns:cfg="urn:example" version="1">
  <!-- keep me -->
  <cfg:item id='b'>three &amp; four</cfg:item>
  <raw><![CDATA[<new> & "quoted">]]></raw>
  <ns:other xmlns:ns="urn:ns">updated</ns:other>
  <cfg:item>added</cfg:item>
</cfg:config>
`
	checkXMLFile(t, path, want)

	resetConfigQueue(t)
	configure()
	out, _ := runXMLTest(t)
	if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second stdout = %q", out)
	}
	checkXMLFile(t, path, want)
}

func TestXMLValuesAndRounding(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("values.xml")
	value := "a < b & c > d \" q ' e\rf\ng\th"
	XML(path, WithRootElement("values")).
		Ensure("s", "text").
		Ensure("b", true).
		Ensure("i", -42).
		Ensure("u", uint(7)).
		Ensure("f", 1.5).
		Ensure("f0", 2.0).
		Ensure("named", xmlTestPort(8080)).
		Ensure("esc", value)
	runXMLTest(t)
	want := "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n" +
		"<values>\n" +
		"  <s>text</s>\n" +
		"  <b>true</b>\n" +
		"  <i>-42</i>\n" +
		"  <u>7</u>\n" +
		"  <f>1.5</f>\n" +
		"  <f0>2</f0>\n" +
		"  <named>8080</named>\n" +
		"  <esc>a &lt; b &amp; c &gt; d \" q ' e&#13;f\ng\th</esc>\n" +
		"</values>\n"
	checkXMLFile(t, path, want)

	// Second run must recognize the escaped values as equal.
	resetConfigQueue(t)
	XML(path, WithRootElement("values")).
		Ensure("s", "text").
		Ensure("b", true).
		Ensure("i", -42).
		Ensure("u", uint(7)).
		Ensure("f", 1.5).
		Ensure("f0", 2.0).
		Ensure("named", xmlTestPort(8080)).
		Ensure("esc", value)
	out, _ := runXMLTest(t)
	if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second stdout = %q", out)
	}
	checkXMLFile(t, path, want)
}

func TestXMLCRLF(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("crlf.xml")
	writeTestFile(t, path, "<root>\r\n  <a>1</a>\r\n  <b>2</b>\r\n</root>\r\n")
	XML(path).Ensure("c", "3", AtEnd())
	XML(path).Section("a").EnsureValue("9")
	XML(path).Remove("b")
	runXMLTest(t)
	checkXMLFile(t, path, "<root>\r\n  <a>9</a>\r\n  <c>3</c>\r\n</root>\r\n")

	// Expanding a self-closing element keeps CRLF line endings.
	resetConfigQueue(t)
	expand := ct.path("crlf-expand.xml")
	writeTestFile(t, expand, "<root>\r\n  <a/>\r\n</root>\r\n")
	XML(expand).Section("a").Ensure("x", "y")
	runXMLTest(t)
	checkXMLFile(t, expand, "<root>\r\n  <a>\r\n    <x>y</x>\r\n  </a>\r\n</root>\r\n")
}

func TestXMLBOM(t *testing.T) {
	t.Run("existing file with declaration", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("bom-decl.xml")
		writeTestFile(t, path, "\ufeff<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<root>\n  <a>1</a>\n</root>\n")
		XML(path).Ensure("b", "2")
		runXMLTest(t)
		checkXMLFile(t, path, "\ufeff<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<root>\n  <a>1</a>\n  <b>2</b>\n</root>\n")
	})

	t.Run("existing file without declaration", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("bom-nodecl.xml")
		writeTestFile(t, path, "\ufeff<root/>\n")
		XML(path).Ensure("a", "1")
		runXMLTest(t)
		checkXMLFile(t, path, "\ufeff<root>\n  <a>1</a>\n</root>\n")
	})

	t.Run("new file from bom and whitespace", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("bom-new.xml")
		writeTestFile(t, path, "\ufeff  \n")
		XML(path, WithRootElement("root")).Ensure("a", "1")
		runXMLTest(t)
		checkXMLFile(t, path, "\ufeff<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<root>\n  <a>1</a>\n</root>\n")
	})

	t.Run("bom only file needs root name", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("bom-only.xml")
		writeTestFile(t, path, "\ufeff")
		XML(path).Ensure("a", "1")
		expectXMLRunError(t, "WithRootElement")
		checkXMLFile(t, path, "\ufeff")
	})
}

func TestXMLSectionPositions(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("section-positions.xml")
	writeTestFile(t, path, `<root>
  <first>1</first>
  <last>2</last>
</root>
`)
	configure := func() {
		XML(path).
			Section("newbegin").Ensure("k", "v", SectionAtBeginning()).
			Section("newend").Ensure("k", "v", SectionAtEnd())
	}
	configure()
	runXMLTest(t)
	want := `<root>
  <newbegin>
    <k>v</k>
  </newbegin>
  <first>1</first>
  <last>2</last>
  <newend>
    <k>v</k>
  </newend>
</root>
`
	checkXMLFile(t, path, want)

	resetConfigQueue(t)
	configure()
	out, _ := runXMLTest(t)
	if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second stdout = %q", out)
	}
	checkXMLFile(t, path, want)
}

func TestXMLIndexedCreationTargets(t *testing.T) {
	t.Run("attribute on appended index", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("index-attr.xml")
		writeTestFile(t, path, `<root>
  <arg>one</arg>
</root>
`)
		configure := func() {
			XML(path).Section("arg").Index(1).Ensure("@flag", "yes")
		}
		configure()
		runXMLTest(t)
		want := `<root>
  <arg>one</arg>
  <arg flag="yes"/>
</root>
`
		checkXMLFile(t, path, want)

		resetConfigQueue(t)
		configure()
		out, _ := runXMLTest(t)
		if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
			t.Fatalf("second stdout = %q", out)
		}
		checkXMLFile(t, path, want)
	})

	t.Run("text on appended index", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("index-text.xml")
		writeTestFile(t, path, `<root>
  <arg>one</arg>
</root>
`)
		XML(path).Section("arg").Index(1).Ensure("#text", "two")
		runXMLTest(t)
		checkXMLFile(t, path, `<root>
  <arg>one</arg>
  <arg>two</arg>
</root>
`)
	})

	t.Run("require section on appended index", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("index-require.xml")
		original := `<root>
  <arg>one</arg>
</root>
`
		writeTestFile(t, path, original)
		XML(path).Section("arg").Index(1).Ensure("@flag", "yes", RequireSection())
		expectXMLRunError(t, "RequireSection")
		checkXMLFile(t, path, original)
	})

	t.Run("ensure value positions without index", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("value-begin.xml")
		writeTestFile(t, path, `<root>
  <other/>
</root>
`)
		XML(path).Section("arg").EnsureValue("v", AtBeginning())
		runXMLTest(t)
		checkXMLFile(t, path, `<root>
  <arg>v</arg>
  <other/>
</root>
`)
	})

	t.Run("new repeated set with index zero appends", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("value-index-begin.xml")
		writeTestFile(t, path, `<root>
  <other/>
</root>
`)
		XML(path).Section("arg").Index(0).EnsureValue("v", AtBeginning())
		runXMLTest(t)
		checkXMLFile(t, path, `<root>
  <other/>
  <arg>v</arg>
</root>
`)
	})
}

func TestXMLRequireSectionNested(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("require-nested.xml")
	original := `<root>
  <a>
    <x>1</x>
  </a>
</root>
`
	writeTestFile(t, path, original)

	t.Run("missing target element", func(t *testing.T) {
		resetConfigQueue(t)
		XML(path).Section("a", "missing").EnsureValue("v", RequireSection())
		expectXMLRunError(t, "RequireSection")
		checkXMLFile(t, path, original)
	})

	t.Run("missing intermediate element", func(t *testing.T) {
		resetConfigQueue(t)
		XML(path).Section("a", "missing").Ensure("k", "v", RequireSection())
		expectXMLRunError(t, "RequireSection")
		checkXMLFile(t, path, original)
	})

	t.Run("existing targets", func(t *testing.T) {
		resetConfigQueue(t)
		XML(path).
			Section("a").Ensure("@ok", "1", RequireSection()).
			Section("a", "x").EnsureValue("2", RequireSection())
		runXMLTest(t)
		checkXMLFile(t, path, `<root>
  <a ok="1">
    <x>2</x>
  </a>
</root>
`)
	})
}

func TestXMLIndentationStyles(t *testing.T) {
	t.Run("four spaces", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("indent4.xml")
		writeTestFile(t, path, "<root>\n    <a/>\n</root>\n")
		XML(path).Section("a").Ensure("b", "1")
		runXMLTest(t)
		checkXMLFile(t, path, "<root>\n    <a>\n        <b>1</b>\n    </a>\n</root>\n")
	})

	t.Run("tabs", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("indent-tab.xml")
		writeTestFile(t, path, "<root>\n\t<a/>\n</root>\n")
		XML(path).Section("a").Ensure("b", "1")
		runXMLTest(t)
		checkXMLFile(t, path, "<root>\n\t<a>\n\t\t<b>1</b>\n\t</a>\n</root>\n")
	})
}

func TestXMLRemoveValueEntityText(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("remove-value-entity.xml")
	writeTestFile(t, path, "<root><arg>a &amp; b</arg><arg>c</arg></root>\n")
	XML(path).Section("arg").RemoveValue("a & b")
	runXMLTest(t)
	checkXMLFile(t, path, "<root><arg>c</arg></root>\n")
}

func TestXMLDOCTYPEVariants(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "system",
			in:   "<!DOCTYPE root SYSTEM \"root.dtd\">\n<root>\n  <a>1</a>\n</root>\n",
			want: "<!DOCTYPE root SYSTEM \"root.dtd\">\n<root>\n  <a>2</a>\n</root>\n",
		},
		{
			name: "public",
			in:   "<!DOCTYPE root PUBLIC \"pub-id\" \"root.dtd\">\n<root><a>1</a></root>\n",
			want: "<!DOCTYPE root PUBLIC \"pub-id\" \"root.dtd\">\n<root><a>2</a></root>\n",
		},
		{
			name: "system with internal subset",
			in:   "<!DOCTYPE root SYSTEM \"root.dtd\" [\n  <!ENTITY unused \"x\">\n]>\n<root><a>1</a></root>\n",
			want: "<!DOCTYPE root SYSTEM \"root.dtd\" [\n  <!ENTITY unused \"x\">\n]>\n<root><a>2</a></root>\n",
		},
		{
			name: "internal subset with comment and element declaration",
			in:   "<!DOCTYPE root [\n  <!-- dtd comment -->\n  <!ELEMENT root ANY>\n]>\n<root><a>1</a></root>\n",
			want: "<!DOCTYPE root [\n  <!-- dtd comment -->\n  <!ELEMENT root ANY>\n]>\n<root><a>2</a></root>\n",
		},
		{
			name: "entity literal containing brackets",
			in:   "<!DOCTYPE root [ <!ENTITY gt \"]>\" > ]><root><a>1</a></root>\n",
			want: "<!DOCTYPE root [ <!ENTITY gt \"]>\" > ]><root><a>2</a></root>\n",
		},
		{
			name: "conditional section is preserved but not interpreted",
			in:   "<!DOCTYPE root [ <![IGNORE[ <!ELEMENT x EMPTY> ]]> ]>\n<root><a>1</a></root>\n",
			want: "<!DOCTYPE root [ <![IGNORE[ <!ELEMENT x EMPTY> ]]> ]>\n<root><a>2</a></root>\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct := setupConfigTest(t)
			path := ct.path("doctype.xml")
			writeTestFile(t, path, tc.in)
			XML(path).Ensure("a", "2")
			runXMLTest(t)
			checkXMLFile(t, path, tc.want)
		})
	}
}

func TestXMLClosingTagInlineWithLastChild(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("inline-close.xml")
	writeTestFile(t, path, "<root>\n  <a/></root>\n")
	XML(path).Ensure("b", "2")
	runXMLTest(t)
	checkXMLFile(t, path, "<root>\n  <a/>\n  <b>2</b>\n</root>\n")
}

func TestXMLPrologAndEpilogPreserved(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("prolog-epilog.xml")
	writeTestFile(t, path, `<?xml version="1.0"?>
<!-- before -->
<root>
  <a>1</a>
</root>
<!-- after -->
<?pi after?>
`)
	XML(path).Ensure("a", "2")
	runXMLTest(t)
	checkXMLFile(t, path, `<?xml version="1.0"?>
<!-- before -->
<root>
  <a>2</a>
</root>
<!-- after -->
<?pi after?>
`)
}

func TestXMLRootHook(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("root-hook.xml")
	writeTestFile(t, path, "<root>\n  <a>1</a>\n</root>\n")
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	XML(path, WithRoot()).Ensure("a", "2")
	var out bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if ct.hookCalls != 1 {
		t.Fatalf("root hook calls = %d, want 1", ct.hookCalls)
	}
	if !strings.Contains(out.String(), "requires root (sudo)") {
		t.Fatalf("plan lacks root note:\n%s", out.String())
	}
	checkXMLFile(t, path, "<root>\n  <a>2</a>\n</root>\n")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}

	resetConfigQueue(t)
	XML(path, WithRoot()).Ensure("a", "2")
	secondOut, _ := runXMLTest(t)
	if ct.hookCalls != 1 {
		t.Fatalf("root hook called again for unchanged file: %d", ct.hookCalls)
	}
	if !strings.Contains(secondOut, "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second stdout = %q", secondOut)
	}
}

func TestXMLDryRunAndPlan(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("dry.xml")
	writeTestFile(t, path, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<root>\n  <a>1</a>\n</root>\n")
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	XML(path).Ensure("b", "2")
	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{DryRun: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("dry-run Run() error: %v", err)
	}
	checkXMLFile(t, path, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<root>\n  <a>1</a>\n</root>\n")
	for _, s := range []string{"Update plan:", "Configuration file (XML):", `b = "2"`, "Dry run: no changes were applied."} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("dry-run stdout missing %q:\n%s", s, out.String())
		}
	}

	resetConfigQueue(t)
	XML(path).Ensure("b", "2")
	out.Reset()
	errOut.Reset()
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if !strings.Contains(out.String(), "Update complete.") {
		t.Fatalf("stdout = %q", out.String())
	}
	checkXMLFile(t, path, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<root>\n  <a>1</a>\n  <b>2</b>\n</root>\n")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}

	// New file dry-run must not create the file.
	resetConfigQueue(t)
	newPath := ct.path("dry-new.xml")
	XML(newPath, WithRootElement("root")).Ensure("a", "1")
	out.Reset()
	errOut.Reset()
	if err := archconf.Run(context.Background(), archconf.Options{DryRun: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("dry-run new Run() error: %v", err)
	}
	if !strings.Contains(out.String(), "Dry run: no changes were applied.") {
		t.Fatalf("dry-run new stdout = %q", out.String())
	}
	checkXMLFileMissing(t, newPath)

	resetConfigQueue(t)
	XML(newPath, WithRootElement("root")).Ensure("a", "1")
	runXMLTest(t)
	checkXMLFile(t, newPath, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<root>\n  <a>1</a>\n</root>\n")
}

func TestXMLOnlyIfMissingSecondRun(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("only-if-missing-second.xml")
	writeTestFile(t, path, "<root><b x=\"1\"/></root>\n")
	XML(path).Section("b").Ensure("@x", "2", OnlyIfMissing())
	out, _ := runXMLTest(t)
	if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
		t.Fatalf("stdout = %q", out)
	}
	checkXMLFile(t, path, "<root><b x=\"1\"/></root>\n")
}
