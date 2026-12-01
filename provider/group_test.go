package provider

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/ephemeral"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func groupSchema(t *testing.T) schema.Schema {
	t.Helper()
	var resp ephemeral.SchemaResponse
	newGroup().Schema(t.Context(), ephemeral.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	return resp.Schema
}

// groupConfig is a configuration of the block; names is nil, an unknown
// value or a list of strings.
func groupConfig(t *testing.T, group, names any) tfsdk.Config {
	t.Helper()
	s := groupSchema(t)
	set := tftypes.Set{ElementType: tftypes.String}
	if list, ok := names.([]string); ok {
		elems := []tftypes.Value{}
		for _, n := range list {
			elems = append(elems, tftypes.NewValue(tftypes.String, n))
		}
		names = elems
	}
	texts := tftypes.Map{ElementType: tftypes.String}
	return tfsdk.Config{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(t.Context()), map[string]tftypes.Value{
		"group":         tftypes.NewValue(tftypes.String, group),
		"names":         tftypes.NewValue(set, names),
		"values":        tftypes.NewValue(texts, nil),
		"values_base64": tftypes.NewValue(texts, nil),
	})}
}

type fakeReader struct {
	values map[string][]byte
	err    error
	group  string
	names  []string
}

func (f *fakeReader) Read(_ context.Context, group string, names []string) (map[string][]byte, error) {
	f.group, f.names = group, names
	return f.values, f.err
}

func open(t *testing.T, r reader, config tfsdk.Config) ephemeral.OpenResponse {
	t.Helper()
	resp := ephemeral.OpenResponse{Result: tfsdk.EphemeralResultData{Schema: config.Schema, Raw: config.Raw}}
	(&groupResource{reader: r}).Open(t.Context(), ephemeral.OpenRequest{Config: config}, &resp)
	return resp
}

func TestSplit(t *testing.T) {
	text, b64 := split(map[string][]byte{"a": []byte("hi"), "b": {0xff, 0x00}, "e": {}})
	if want := map[string]string{"a": "hi", "e": ""}; !reflect.DeepEqual(text, want) {
		t.Errorf("text %v", text)
	}
	if want := map[string]string{"a": "aGk=", "b": "/wA=", "e": ""}; !reflect.DeepEqual(b64, want) {
		t.Errorf("base64 %v", b64)
	}
	if text, b64 := split(nil); text == nil || b64 == nil {
		t.Error("nil maps for an empty group")
	}
}

func TestOpen(t *testing.T) {
	r := &fakeReader{values: map[string][]byte{"a": []byte("hi"), "b": {0xff}}}
	resp := open(t, r, groupConfig(t, "prod", []string{"a", "b"}))
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if r.group != "prod" || !reflect.DeepEqual(r.names, []string{"a", "b"}) {
		t.Errorf("read %q %v", r.group, r.names)
	}
	var got groupModel
	if diags := resp.Result.Get(t.Context(), &got); diags.HasError() {
		t.Fatal(diags)
	}
	if v := got.Values.Elements(); len(v) != 1 || v["a"].String() != `"hi"` {
		t.Errorf("values %v", v)
	}
	if v := got.ValuesBase64.Elements(); len(v) != 2 || v["b"].String() != `"/w=="` {
		t.Errorf("values_base64 %v", v)
	}
}

func TestOpenWithoutNamesReadsEverything(t *testing.T) {
	r := &fakeReader{}
	if resp := open(t, r, groupConfig(t, "prod", nil)); resp.Diagnostics.HasError() || len(r.names) != 0 {
		t.Errorf("%v, names %v", resp.Diagnostics, r.names)
	}
}

func TestOpenReportsTheReadersError(t *testing.T) {
	resp := open(t, &fakeReader{err: errors.New("no such thing")}, groupConfig(t, "prod", nil))
	if errs := resp.Diagnostics.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Detail(), "no such thing") {
		t.Errorf("%v", resp.Diagnostics)
	}
}

func TestOpenBeforeTheProviderIsKnown(t *testing.T) {
	g := newGroup().(*groupResource)
	var conf ephemeral.ConfigureResponse
	g.Configure(t.Context(), ephemeral.ConfigureRequest{}, &conf)
	if conf.Diagnostics.HasError() {
		t.Fatal(conf.Diagnostics)
	}
	resp := open(t, g.reader, groupConfig(t, "prod", nil))
	if errs := resp.Diagnostics.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Detail(), "not known yet") {
		t.Errorf("%v", resp.Diagnostics)
	}
}

func TestValidate(t *testing.T) {
	for _, test := range []struct {
		name         string
		group, names any
		errorAt      string
	}{
		{"whole group", "prod", nil, ""},
		{"names", "prod", []string{"a"}, ""},
		{"unknown", tftypes.UnknownValue, tftypes.UnknownValue, ""},
		{"empty group", "", nil, "group"},
		{"no names", "prod", []string{}, "names"},
	} {
		var resp ephemeral.ValidateConfigResponse
		(&groupResource{}).ValidateConfig(t.Context(), ephemeral.ValidateConfigRequest{Config: groupConfig(t, test.group, test.names)}, &resp)
		if test.errorAt == "" && resp.Diagnostics.HasError() || test.errorAt != "" && !hasErrorAt(resp.Diagnostics, test.errorAt) {
			t.Errorf("%s: %v", test.name, resp.Diagnostics)
		}
	}
}
