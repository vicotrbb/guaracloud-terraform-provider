// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"net/netip"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vicotrbb/terraform-provider-guaracloud/internal/client"
)

var (
	_ resource.ResourceWithImportState    = &databasePublicAccessResource{}
	_ resource.ResourceWithValidateConfig = &databasePublicAccessResource{}
)

type databasePublicAccessResource struct{ resourceBase }

type databasePublicAccessModel struct {
	ProjectID    types.String `tfsdk:"project_id"`
	ServiceID    types.String `tfsdk:"service_id"`
	AllowedCIDRs types.Set    `tfsdk:"allowed_cidrs"`
	Host         types.String `tfsdk:"host"`
	Port         types.Int64  `tfsdk:"port"`
	Protocol     types.String `tfsdk:"protocol"`
}

func (m *databasePublicAccessModel) set(ctx context.Context, a *client.PublicAccess) (diags diag.Diagnostics) {
	m.AllowedCIDRs, diags = types.SetValueFrom(ctx, types.StringType, append([]string{}, a.AllowedCIDRs...))
	m.Host = types.StringPointerValue(a.Host)
	m.Port = types.Int64Value(a.Port)
	m.Protocol = types.StringValue(a.Protocol)
	return diags
}

// ipv4CIDR requires the form the API stores, so that the state always matches.
type ipv4CIDR struct{}

func (ipv4CIDR) Description(context.Context) string {
	return "must be an IPv4 range in CIDR notation, such as 203.0.113.7/32"
}

func (v ipv4CIDR) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v ipv4CIDR) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	p, err := netip.ParsePrefix(req.ConfigValue.ValueString())
	if err != nil || !p.Addr().Is4() || p != p.Masked() {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid address range", req.ConfigValue.ValueString()+" "+v.Description(ctx)+", with no address bits set after the prefix.")
	}
}

func (r *databasePublicAccessResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_database_public_access"
}

func (r *databasePublicAccessResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lets clients outside Guara Cloud connect to a PostgreSQL, MongoDB, Redis or Valkey database, always over TLS. Destroying this resource turns public access off.\n\n" +
			"-> Turning it on for the first time restarts a Redis or Valkey database once.",
		Attributes: map[string]schema.Attribute{
			"project_id": parentIDAttribute("ID of the project."),
			"service_id": parentIDAttribute("ID of the database service."),
			"allowed_cidrs": schema.SetAttribute{
				MarkdownDescription: "IPv4 ranges allowed to connect, in CIDR notation, such as `203.0.113.7/32`. **An empty set allows any address.**",
				ElementType:         types.StringType,
				Required:            true,
				Validators:          []validator.Set{setvalidator.ValueStringsAre(ipv4CIDR{})},
			},
			"host": idAttribute("Public host name."),
			"port": schema.Int64Attribute{
				MarkdownDescription: "Public port.",
				Computed:            true,
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"protocol": idAttribute("Protocol clients use: `postgresql`, `mongodb` or `redis`."),
		},
	}
}

func (r *databasePublicAccessResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cidrs types.Set
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("allowed_cidrs"), &cidrs)...)
	if !cidrs.IsNull() && !cidrs.IsUnknown() && len(cidrs.Elements()) == 0 {
		resp.Diagnostics.AddAttributeWarning(path.Root("allowed_cidrs"), "Database open to the internet",
			"An empty allowed_cidrs lets any address try to connect to this database. List the ranges that need access.")
	}
}

func (r *databasePublicAccessResource) enable(ctx context.Context, m *databasePublicAccessModel) (diags diag.Diagnostics) {
	cidrs := []string{}
	diags.Append(m.AllowedCIDRs.ElementsAs(ctx, &cidrs, false)...)
	if diags.HasError() {
		return diags
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	a, err := r.client.UpdatePublicAccess(ctx, m.ProjectID.ValueString(), m.ServiceID.ValueString(), true, cidrs)
	if err != nil {
		diags.AddError("Could not turn on public access", err.Error())
		return diags
	}
	diags.Append(m.set(ctx, a)...)
	return diags
}

func (r *databasePublicAccessResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m databasePublicAccessModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if resp.Diagnostics.Append(r.enable(ctx, &m)...); !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *databasePublicAccessResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m databasePublicAccessModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	a, err := r.client.GetPublicAccess(ctx, m.ProjectID.ValueString(), m.ServiceID.ValueString())
	if client.IsNotFound(err) || (err == nil && !a.Enabled) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the public access", err.Error())
		return
	}
	resp.Diagnostics.Append(m.set(ctx, a)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *databasePublicAccessResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m databasePublicAccessModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if resp.Diagnostics.Append(r.enable(ctx, &m)...); !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *databasePublicAccessResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m databasePublicAccessModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	cidrs := []string{}
	resp.Diagnostics.Append(m.AllowedCIDRs.ElementsAs(ctx, &cidrs, false)...)
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	_, err := r.client.UpdatePublicAccess(ctx, m.ProjectID.ValueString(), m.ServiceID.ValueString(), false, cidrs)
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Could not turn off public access", err.Error())
	}
}

func (r *databasePublicAccessResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importIDs(ctx, req, resp, "project_id", "service_id")
}
