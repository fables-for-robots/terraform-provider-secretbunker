package provider

import (
	"context"
	"encoding/base64"
	"fmt"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// reader is what the block needs of *bunker.Reader.
type reader interface {
	Read(ctx context.Context, group string, names []string) (map[string][]byte, error)
}

// groupResource is ephemeral "secretbunker_group".
type groupResource struct {
	reader reader // nil until the provider is configured
}

var (
	_ ephemeral.EphemeralResourceWithConfigure      = (*groupResource)(nil)
	_ ephemeral.EphemeralResourceWithValidateConfig = (*groupResource)(nil)
)

func newGroup() ephemeral.EphemeralResource { return &groupResource{} }

type groupModel struct {
	Group        types.String `tfsdk:"group"`
	Names        types.Set    `tfsdk:"names"`
	Values       types.Map    `tfsdk:"values"`
	ValuesBase64 types.Map    `tfsdk:"values_base64"`
}

func (g *groupResource) Metadata(_ context.Context, _ ephemeral.MetadataRequest, resp *ephemeral.MetadataResponse) {
	resp.TypeName = "secretbunker_group"
}

func (g *groupResource) Schema(_ context.Context, _ ephemeral.SchemaRequest, resp *ephemeral.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The secrets of a group. They are read whenever OpenTofu plans or applies, and kept in neither state nor plan. The provider's key needs `read` on the group.",
		Attributes: map[string]schema.Attribute{
			"group": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The group to read.",
			},
			"names": schema.SetAttribute{
				Optional:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "The secrets to read, each of which must exist. Default: the whole group.",
			},
			"values": schema.MapAttribute{
				Computed:            true,
				Sensitive:           true,
				ElementType:         types.StringType,
				MarkdownDescription: "The secrets that are text (valid UTF-8), by name.",
			},
			"values_base64": schema.MapAttribute{
				Computed:            true,
				Sensitive:           true,
				ElementType:         types.StringType,
				MarkdownDescription: "All of the secrets, base64-encoded, by name.",
			},
		},
	}
}

func (g *groupResource) ValidateConfig(ctx context.Context, req ephemeral.ValidateConfigRequest, resp *ephemeral.ValidateConfigResponse) {
	var model groupModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !model.Group.IsUnknown() && model.Group.ValueString() == "" {
		resp.Diagnostics.AddAttributeError(path.Root("group"), "No group", "group must not be empty.")
	}
	if !model.Names.IsNull() && !model.Names.IsUnknown() && len(model.Names.Elements()) == 0 {
		resp.Diagnostics.AddAttributeError(path.Root("names"), "No names",
			"names must not be empty. Leave it out to read the whole group.")
	}
}

func (g *groupResource) Configure(_ context.Context, req ephemeral.ConfigureRequest, resp *ephemeral.ConfigureResponse) {
	if req.ProviderData == nil {
		return // validating, or the provider's configuration is not known
	}
	r, ok := req.ProviderData.(reader)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Got %T. This is a bug in the provider.", req.ProviderData))
		return
	}
	g.reader = r
}

func (g *groupResource) Open(ctx context.Context, req ephemeral.OpenRequest, resp *ephemeral.OpenResponse) {
	if g.reader == nil {
		resp.Diagnostics.AddError("Provider not configured",
			"The configuration of the provider secretbunker is not known yet: one of its arguments depends on something that is still to be applied. Apply that first, with -target.")
		return
	}
	var model groupModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	var names []string
	resp.Diagnostics.Append(model.Names.ElementsAs(ctx, &names, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	values, err := g.reader.Read(ctx, model.Group.ValueString(), names)
	if err != nil {
		resp.Diagnostics.AddError("Cannot read secrets from the bunker", err.Error())
		return
	}

	text, b64 := split(values)
	var diags diag.Diagnostics
	model.Values, diags = types.MapValueFrom(ctx, types.StringType, text)
	resp.Diagnostics.Append(diags...)
	model.ValuesBase64, diags = types.MapValueFrom(ctx, types.StringType, b64)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.Result.Set(ctx, &model)...)
}

// split gives the values that are text as they are, and all of them in
// base64.
func split(values map[string][]byte) (text, b64 map[string]string) {
	text, b64 = map[string]string{}, map[string]string{}
	for name, value := range values {
		if utf8.Valid(value) {
			text[name] = string(value)
		}
		b64[name] = base64.StdEncoding.EncodeToString(value)
	}
	return text, b64
}
