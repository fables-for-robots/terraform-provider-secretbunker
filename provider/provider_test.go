package provider

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/fables-for-robots/terraform-provider-secretbunker/bunker"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/tmc/go-iroh/key"
)

func newKey(t *testing.T) key.SecretKey {
	t.Helper()
	k, err := key.GenerateSecretKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func schemaOf(t *testing.T, p provider.Provider) provider.SchemaResponse {
	t.Helper()
	var resp provider.SchemaResponse
	p.Schema(t.Context(), provider.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	return resp
}

// configure runs Configure with the given arguments; those left out are null.
func configure(t *testing.T, env map[string]string, args map[string]any) provider.ConfigureResponse {
	t.Helper()
	p := &bunkerProvider{getenv: func(name string) string { return env[name] }}
	s := schemaOf(t, p).Schema
	list := tftypes.List{ElementType: tftypes.String}
	value := func(typ tftypes.Type, name string) tftypes.Value {
		switch v := args[name].(type) {
		case []string:
			var elems []tftypes.Value
			for _, e := range v {
				elems = append(elems, tftypes.NewValue(tftypes.String, e))
			}
			return tftypes.NewValue(typ, elems)
		default:
			return tftypes.NewValue(typ, v)
		}
	}
	var resp provider.ConfigureResponse
	p.Configure(t.Context(), provider.ConfigureRequest{Config: tfsdk.Config{
		Schema: s,
		Raw: tftypes.NewValue(s.Type().TerraformType(t.Context()), map[string]tftypes.Value{
			"server":   value(tftypes.String, "server"),
			"key_file": value(tftypes.String, "key_file"),
			"addrs":    value(list, "addrs"),
		}),
	}}, &resp)
	return resp
}

func hasErrorAt(diags diag.Diagnostics, attribute string) bool {
	for _, d := range diags.Errors() {
		if d, ok := d.(diag.DiagnosticWithPath); ok && strings.HasPrefix(d.Path().String(), path.Root(attribute).String()) {
			return true
		}
	}
	return false
}

func TestSchemasAreValid(t *testing.T) {
	ctx := context.Background()
	p := New("test")()
	if diags := schemaOf(t, p).Schema.ValidateImplementation(ctx); diags.HasError() {
		t.Error(diags)
	}
	var meta provider.MetadataResponse
	p.Metadata(ctx, provider.MetadataRequest{}, &meta)
	if meta.TypeName != "secretbunker" || meta.Version != "test" {
		t.Errorf("metadata %+v", meta)
	}

	s := groupSchema(t)
	if diags := s.ValidateImplementation(ctx); diags.HasError() {
		t.Error(diags)
	}
	for _, name := range []string{"values", "values_base64"} {
		if a := s.Attributes[name]; !a.IsComputed() || !a.IsSensitive() || a.IsOptional() || a.IsRequired() {
			t.Errorf("%s is %+v", name, a)
		}
	}
	if !s.Attributes["group"].IsRequired() || !s.Attributes["names"].IsOptional() {
		t.Error("group is required and names is optional")
	}
}

func TestNothingButTheEphemeralResource(t *testing.T) {
	p := New("test")()
	if n := len(p.Resources(t.Context())); n != 0 {
		t.Errorf("%d resources", n)
	}
	if n := len(p.DataSources(t.Context())); n != 0 {
		t.Errorf("%d data sources", n)
	}
	if n := len(p.(provider.ProviderWithEphemeralResources).EphemeralResources(t.Context())); n != 1 {
		t.Errorf("%d ephemeral resources", n)
	}
}

func TestConfigureServer(t *testing.T) {
	seed := newKey(t).Bytes()
	id := newKey(t).Public().EndpointID().String()
	env := func(server string) map[string]string {
		return map[string]string{bunker.EnvKey: hex.EncodeToString(seed[:]), EnvServer: server}
	}

	for name, resp := range map[string]provider.ConfigureResponse{
		"none":         configure(t, env(""), nil),
		"malformed":    configure(t, env(""), map[string]any{"server": "nope"}),
		"bad variable": configure(t, env("nope"), nil),
	} {
		if !hasErrorAt(resp.Diagnostics, "server") || resp.EphemeralResourceData != nil {
			t.Errorf("%s: %v", name, resp.Diagnostics)
		}
	}
	for _, addr := range []string{"nope", "bunker.example:4433", "192.0.2.10"} {
		resp := configure(t, env(id), map[string]any{"addrs": []string{addr}})
		if !hasErrorAt(resp.Diagnostics, "addrs") || resp.EphemeralResourceData != nil {
			t.Errorf("%s: %v", addr, resp.Diagnostics)
		}
	}

	for name, resp := range map[string]provider.ConfigureResponse{
		"argument": configure(t, env("nope"), map[string]any{"server": id, "addrs": []string{"192.0.2.10:4433"}}),
		"variable": configure(t, env(id), nil),
	} {
		if resp.Diagnostics.HasError() || resp.EphemeralResourceData == nil {
			t.Errorf("%s: %v", name, resp.Diagnostics)
		}
		if resp.ResourceData != nil || resp.DataSourceData != nil {
			t.Errorf("%s: data for other kinds", name)
		}
	}
}

func TestConfigureWithoutKey(t *testing.T) {
	id := newKey(t).Public().EndpointID().String()
	resp := configure(t, map[string]string{"HOME": t.TempDir()}, map[string]any{"server": id})
	if !hasErrorAt(resp.Diagnostics, "key_file") {
		t.Error(resp.Diagnostics)
	}
}

func TestConfigureUnknown(t *testing.T) {
	id := newKey(t).Public().EndpointID().String()
	for _, args := range []map[string]any{
		{"server": tftypes.UnknownValue},
		{"server": id, "key_file": tftypes.UnknownValue},
		{"server": id, "addrs": tftypes.UnknownValue},
	} {
		resp := configure(t, nil, args)
		if resp.Diagnostics.HasError() || resp.EphemeralResourceData != nil {
			t.Errorf("%v: %v", args, resp.Diagnostics)
		}
	}
}
