// Package provider is the rosform OpenTofu/Terraform provider. Its resources are generated at run
// time from the RouterOS schema embedded in the binary (schema/routeros-7.25.json): every
// singleton menu, list menu with a key, fixed menu with a key and ordered menu gets one resource
// type, named after the menu path (/ip/firewall/filter is rosform_ip_firewall_filter).
package provider

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/bakedChicken/rosform/internal/client"
	rosschema "github.com/bakedChicken/rosform/schema"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Provider is the rosform provider.
type Provider struct {
	version string
	specs   []menuSpec
}

var _ provider.Provider = (*Provider)(nil)

// New returns a constructor of the provider for the embedded RouterOS 7.25 schema.
func New(version string) func() provider.Provider {
	specs, err := embeddedSpecs()
	if err != nil {
		panic(err) // the embedded schema is tested; this cannot happen in a released binary
	}
	return func() provider.Provider { return &Provider{version: version, specs: specs} }
}

// embeddedSpecs returns the resources generated from the embedded schema.
func embeddedSpecs() ([]menuSpec, error) {
	s, err := loadSchema(rosschema.RouterOS725)
	if err != nil {
		return nil, err
	}
	return buildSpecs(s)
}

type providerModel struct {
	URL          types.String `tfsdk:"url"`
	Username     types.String `tfsdk:"username"`
	Password     types.String `tfsdk:"password"`
	PasswordFile types.String `tfsdk:"password_file"`
	Insecure     types.Bool   `tfsdk:"insecure"`
	Timeout      types.String `tfsdk:"timeout"`
}

func (p *Provider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "rosform"
	resp.Version = p.version
}

func (p *Provider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Declarative MikroTik RouterOS through its REST API, with resources generated from the RouterOS 7.25 schema.",
		Attributes: map[string]schema.Attribute{
			"url": schema.StringAttribute{
				Optional:    true,
				Description: "Router base URL, such as https://192.0.2.1 (REST is under /rest). Default: $ROSFORM_URL.",
			},
			"username": schema.StringAttribute{
				Optional:    true,
				Description: "RouterOS user. Default: $ROSFORM_USERNAME, else admin.",
			},
			"password": schema.StringAttribute{
				Optional:    true,
				Sensitive:   true,
				Description: "Password. Default: $ROSFORM_PASSWORD. Conflicts with password_file.",
			},
			"password_file": schema.StringAttribute{
				Optional:    true,
				Description: "File holding the password (a trailing newline is dropped). Default: $ROSFORM_PASSWORD_FILE.",
			},
			"insecure": schema.BoolAttribute{
				Optional:    true,
				Description: "Skip TLS certificate verification (self-signed router certificates).",
			},
			"timeout": schema.StringAttribute{
				Optional:    true,
				Description: "Timeout of each REST request as a Go duration, such as 30s (the default).",
			},
		},
	}
}

func (p *Provider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var m providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	pick := func(v types.String, env, def string) (string, bool) {
		if v.IsUnknown() {
			return "", false
		}
		if !v.IsNull() {
			return v.ValueString(), true
		}
		if e := os.Getenv(env); e != "" {
			return e, true
		}
		return def, true
	}
	url, ok1 := pick(m.URL, "ROSFORM_URL", "")
	user, ok2 := pick(m.Username, "ROSFORM_USERNAME", "admin")
	password, ok3 := pick(m.Password, "ROSFORM_PASSWORD", "")
	passwordFile, ok4 := pick(m.PasswordFile, "ROSFORM_PASSWORD_FILE", "")
	if !ok1 || !ok2 || !ok3 || !ok4 || m.Insecure.IsUnknown() || m.Timeout.IsUnknown() {
		// Known only at apply; resources report the missing client if they are used before.
		return
	}
	if url == "" {
		resp.Diagnostics.AddAttributeError(path.Root("url"), "Missing router URL", "Set url in the provider block or ROSFORM_URL.")
		return
	}
	if !m.Password.IsNull() && !m.PasswordFile.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("password_file"), "Conflicting password settings", "Set password or password_file, not both.")
		return
	}
	if m.Password.IsNull() && passwordFile != "" {
		b, err := os.ReadFile(passwordFile)
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("password_file"), "Reading the password file", err.Error())
			return
		}
		password = strings.TrimRight(string(b), "\r\n")
	}
	var timeout time.Duration
	if !m.Timeout.IsNull() {
		d, err := time.ParseDuration(m.Timeout.ValueString())
		if err != nil || d <= 0 {
			resp.Diagnostics.AddAttributeError(path.Root("timeout"), "Bad timeout", fmt.Sprintf("%q is not a positive Go duration", m.Timeout.ValueString()))
			return
		}
		timeout = d
	}
	c, err := client.New(client.Config{
		URL:      url,
		Username: user,
		Password: password,
		Insecure: m.Insecure.ValueBool(),
		Timeout:  timeout,
	})
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("url"), "Bad router URL", err.Error())
		return
	}
	resp.ResourceData = c
	resp.DataSourceData = c
}

func (p *Provider) Resources(context.Context) []func() resource.Resource {
	out := make([]func() resource.Resource, 0, len(p.specs))
	for i := range p.specs {
		spec := &p.specs[i]
		if spec.Kind == kindTable {
			out = append(out, func() resource.Resource { return &tableResource{spec: spec} })
		} else {
			out = append(out, func() resource.Resource { return &itemResource{spec: spec} })
		}
	}
	return out
}

func (p *Provider) DataSources(context.Context) []func() datasource.DataSource { return nil }
