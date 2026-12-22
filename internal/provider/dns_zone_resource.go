// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vicotrbb/terraform-provider-guaracloud/internal/client"
)

var _ resource.ResourceWithImportState = &dnsZoneResource{}

type dnsZoneResource struct{ resourceBase }

type dnsZoneModel struct {
	ID          types.String `tfsdk:"id"`
	ProjectID   types.String `tfsdk:"project_id"`
	Name        types.String `tfsdk:"name"`
	Status      types.String `tfsdk:"status"`
	Nameservers types.List   `tfsdk:"nameservers"`
}

func (m *dnsZoneModel) set(ctx context.Context, z *client.DNSZone) (diags diag.Diagnostics) {
	m.ID = types.StringValue(z.ID)
	m.ProjectID = types.StringValue(z.ProjectID)
	m.Name = keepUnlessChanged(m.Name, z.Name, z.UnicodeName)
	m.Status = types.StringValue(z.Status)
	m.Nameservers, diags = types.ListValueFrom(ctx, types.StringType, z.Nameservers)
	return diags
}

func (r *dnsZoneResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dns_zone"
}

func (r *dnsZoneResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A domain hosted on Guara DNS.\n\n" +
			"~> The zone is `pending` until you set its `nameservers`, and only those, at your registrar. A zone that stays pending for 14 days is released, and Terraform then plans to create it again.",
		Attributes: map[string]schema.Attribute{
			"id":         idAttribute("Zone ID."),
			"project_id": parentIDAttribute("ID of the project."),
			"name": schema.StringAttribute{
				MarkdownDescription: "The registered domain, such as `example.com.br`, in lowercase; not a subdomain. Changing it creates a new resource.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{replaceIfOtherDomain()},
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 253),
					stringvalidator.RegexMatches(canonicalName, canonicalNameMessage),
				},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "`pending` until the registry lists the Guara nameservers for the domain, then `active`.",
				Computed:            true,
			},
			"nameservers": schema.ListAttribute{
				MarkdownDescription: "Nameservers to set at the registrar.",
				ElementType:         types.StringType,
				Computed:            true,
			},
		},
	}
}

func (r *dnsZoneResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m dnsZoneModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	z, err := r.client.CreateDNSZone(ctx, m.ProjectID.ValueString(), m.Name.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Could not create the DNS zone", err.Error())
		return
	}
	resp.Diagnostics.Append(m.set(ctx, z)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *dnsZoneResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m dnsZoneModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	z, err := r.client.FindDNSZone(ctx, func(z *client.DNSZone) bool { return z.ID == m.ID.ValueString() })
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the DNS zone", err.Error())
		return
	}
	resp.Diagnostics.Append(m.set(ctx, z)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

// Update only records another spelling of the same name.
func (r *dnsZoneResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m dnsZoneModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	z, err := r.client.FindDNSZone(ctx, func(z *client.DNSZone) bool { return z.ID == m.ID.ValueString() })
	if err != nil {
		resp.Diagnostics.AddError("Could not read the DNS zone", err.Error())
		return
	}
	resp.Diagnostics.Append(m.set(ctx, z)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *dnsZoneResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m dnsZoneModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteDNSZone(ctx, m.ProjectID.ValueString(), m.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Could not delete the DNS zone", err.Error())
	}
}

func (r *dnsZoneResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importIDs(ctx, req, resp, "id")
}
