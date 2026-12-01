// Package provider is the OpenTofu provider for secret-bunker-iroh.
package provider

import (
	"context"
	"fmt"
	"net/netip"
	"os"

	"github.com/fables-for-robots/terraform-provider-secretbunker/bunker"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/tmc/go-iroh/key"
)

// EnvServer is the variable that names the bunker when the argument server
// does not.
const EnvServer = "SECRET_BUNKER_SERVER"

// New returns what makes a provider of the given version.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &bunkerProvider{version: version, getenv: os.Getenv}
	}
}

type bunkerProvider struct {
	version string
	getenv  func(string) string
}

var _ provider.ProviderWithEphemeralResources = (*bunkerProvider)(nil)

type providerModel struct {
	Server  types.String `tfsdk:"server"`
	Addrs   types.List   `tfsdk:"addrs"`
	KeyFile types.String `tfsdk:"key_file"`
}

func (p *bunkerProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "secretbunker"
	resp.Version = p.version
}

func (p *bunkerProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads secrets from a [secret-bunker-iroh](https://github.com/fables-for-robots/secret-bunker-iroh) bunker.",
		Attributes: map[string]schema.Attribute{
			"server": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "The bunker's EndpointId. Default: the variable `" + EnvServer + "`.",
			},
			"addrs": schema.ListAttribute{
				Optional:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Addresses (`ip:port`) to dial the bunker at, using neither relays nor discovery.",
			},
			"key_file": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "File that holds the iroh key to connect with. Default: the key in the variable `" + bunker.EnvKey +
					"`, else the file named by `" + bunker.EnvKeyFile + "`, else the client key of the secret-bunker-iroh CLI.",
			},
		},
	}
}

func (p *bunkerProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var model providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// While planning, an argument may still be unknown. A block that is
	// opened then says so.
	if model.Server.IsUnknown() || model.KeyFile.IsUnknown() || model.Addrs.IsUnknown() {
		return
	}
	for _, e := range model.Addrs.Elements() {
		if e.IsUnknown() {
			return
		}
	}

	cfg := bunker.Config{Server: model.Server.ValueString()}
	if cfg.Server == "" {
		cfg.Server = p.getenv(EnvServer)
	}
	if cfg.Server == "" {
		resp.Diagnostics.AddAttributeError(path.Root("server"), "No bunker",
			"Set server, or the variable "+EnvServer+", to the bunker's EndpointId.")
	} else if _, err := key.ParseEndpointID(cfg.Server); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("server"), "Malformed EndpointId",
			fmt.Sprintf("%q is not an EndpointId: %v.", cfg.Server, err))
	}

	resp.Diagnostics.Append(model.Addrs.ElementsAs(ctx, &cfg.Addrs, false)...)
	for i, addr := range cfg.Addrs {
		if _, err := netip.ParseAddrPort(addr); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("addrs").AtListIndex(i), "Malformed address",
				fmt.Sprintf("%q is not an ip:port.", addr))
		}
	}

	k, err := bunker.FindKey(model.KeyFile.ValueString(), p.getenv)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("key_file"), "No usable key", err.Error())
	}
	cfg.Key = k

	if !resp.Diagnostics.HasError() {
		resp.EphemeralResourceData = bunker.NewReader(cfg)
	}
}

func (p *bunkerProvider) EphemeralResources(context.Context) []func() ephemeral.EphemeralResource {
	return []func() ephemeral.EphemeralResource{newGroup}
}

func (p *bunkerProvider) Resources(context.Context) []func() resource.Resource { return nil }

func (p *bunkerProvider) DataSources(context.Context) []func() datasource.DataSource { return nil }
