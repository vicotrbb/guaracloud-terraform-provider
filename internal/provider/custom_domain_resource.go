// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vicotrbb/terraform-provider-guaracloud/internal/client"
)

var (
	_ resource.ResourceWithImportState = &customDomainResource{}

	// The API lowercases names and drops the trailing dot, which would not match the configuration.
	canonicalName = regexp.MustCompile(`^[^A-Z\s]*[^A-Z\s.]$`)
)

const canonicalNameMessage = "must be lowercase and must not end with a dot"

type customDomainResource struct{ resourceBase }

type customDomainModel struct {
	ID              types.String `tfsdk:"id"`
	ProjectID       types.String `tfsdk:"project_id"`
	ServiceID       types.String `tfsdk:"service_id"`
	Domain          types.String `tfsdk:"domain"`
	DNSProvider     types.String `tfsdk:"dns_provider"`
	AcknowledgeApex types.Bool   `tfsdk:"acknowledge_apex"`
	Status          types.String `tfsdk:"status"`
	CNAMETarget     types.String `tfsdk:"cname_target"`
	DNSRecords      types.List   `tfsdk:"dns_records"`
	DNSZoneID       types.String `tfsdk:"dns_zone_id"`
}

type domainRecordModel struct {
	Type  types.String `tfsdk:"type"`
	Name  types.String `tfsdk:"name"`
	Value types.String `tfsdk:"value"`
	When  types.String `tfsdk:"when"`
}

var domainRecordType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"type": types.StringType, "name": types.StringType, "value": types.StringType, "when": types.StringType,
}}

func (m *customDomainModel) set(ctx context.Context, d *client.Domain) (diags diag.Diagnostics) {
	m.ID = types.StringValue(d.ID)
	m.Domain = keepUnlessChanged(m.Domain, d.Domain, d.UnicodeDomain)
	m.Status = types.StringValue(d.Status)
	m.CNAMETarget = types.StringPointerValue(d.CNAMETarget)
	m.DNSZoneID = types.StringNull()
	if d.DNSZone != nil {
		m.DNSZoneID = types.StringValue(d.DNSZone.ID)
	}
	records := make([]domainRecordModel, 0, len(d.DNSRecords))
	for _, r := range d.DNSRecords {
		records = append(records, domainRecordModel{
			Type: types.StringValue(r.Type), Name: types.StringValue(r.Name), Value: types.StringValue(r.Value), When: types.StringValue(r.When),
		})
	}
	m.DNSRecords, diags = types.ListValueFrom(ctx, domainRecordType, records)
	return diags
}

// replaceIfOtherProvider ignores a provider that is not known, as after an
// import, because the API does not report it.
func replaceIfOtherProvider() planmodifier.String {
	const description = "Changing the DNS provider creates a new resource."
	return stringplanmodifier.RequiresReplaceIf(func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
		resp.RequiresReplace = !req.StateValue.IsNull() && !req.ConfigValue.IsNull()
	}, description, description)
}

func (r *customDomainResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_custom_domain"
}

func (r *customDomainResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	computed := func(description string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: description, Computed: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A custom domain of a web service, with an automatic HTTPS certificate.\n\n" +
			"Terraform does not wait for the domain to become active: outside Guara DNS, that needs the records in `dns_records`, which you can create in the same configuration. The service must be `public` for the domain to answer.",
		Attributes: map[string]schema.Attribute{
			"id":         idAttribute("Domain ID."),
			"project_id": parentIDAttribute("ID of the project."),
			"service_id": parentIDAttribute("ID of the service."),
			"domain": schema.StringAttribute{
				MarkdownDescription: "Host name, such as `app.example.com`, in lowercase. A wildcard such as `*.example.com` needs the domain on Guara DNS. Changing it creates a new resource.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{replaceIfOtherDomain()},
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 253),
					stringvalidator.RegexMatches(canonicalName, canonicalNameMessage),
				},
			},
			"dns_provider": schema.StringAttribute{
				MarkdownDescription: "Where the DNS of the domain lives: `guara_dns` or `external`. Defaults to your Guara DNS zone for the domain when there is one, and to `external` otherwise. With `guara_dns`, the platform creates the zone if it does not exist, and Terraform does not manage it; create a `guaracloud_dns_zone` first to manage it. Changing it creates a new resource.",
				Optional:            true,
				PlanModifiers:       []planmodifier.String{replaceIfOtherProvider()},
				Validators:          []validator.String{stringvalidator.OneOf("guara_dns", "external")},
			},
			"acknowledge_apex": schema.BoolAttribute{
				MarkdownDescription: "Must be `true` to add a root domain, such as `example.com`, whose DNS is not on Guara DNS. Your DNS provider must support ALIAS, ANAME or CNAME flattening. Only used when the domain is added.",
				Optional:            true,
			},
			"status":       computed("`pending_dns` until the DNS records are found, then `active`."),
			"cname_target": computed("Host name the domain must point at; null when it needs no DNS setup."),
			"dns_records": schema.ListNestedAttribute{
				MarkdownDescription: "Records to create at your DNS provider. Empty when Guara DNS serves the domain.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"type":  computed("`CNAME`, `TXT` or `ALIAS`. `ALIAS` stands for any record that points a root domain at a host name."),
					"name":  computed("Record name."),
					"value": computed("Record value."),
					"when":  computed("`now`, or `after_active` for a record to create only once the domain is active."),
				}},
			},
			"dns_zone_id": computed("ID of the Guara DNS zone that serves the domain, if any."),
		},
	}
}

func (r *customDomainResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m customDomainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	body := client.Fields{"domain": m.Domain.ValueString()}
	if !m.DNSProvider.IsNull() {
		body["dns_provider"] = m.DNSProvider.ValueString()
	}
	if !m.AcknowledgeApex.IsNull() {
		body["acknowledge_apex"] = m.AcknowledgeApex.ValueBool()
	}
	d, err := r.client.AddDomain(ctx, m.ProjectID.ValueString(), m.ServiceID.ValueString(), body)
	if err != nil {
		resp.Diagnostics.AddError("Could not add the domain", err.Error())
		return
	}
	resp.Diagnostics.Append(m.set(ctx, d)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *customDomainResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m customDomainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	d, err := r.client.GetDomain(ctx, m.ProjectID.ValueString(), m.ServiceID.ValueString(), m.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the domain", err.Error())
		return
	}
	resp.Diagnostics.Append(m.set(ctx, d)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

// Update only records settings that matter when the domain is added.
func (r *customDomainResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m customDomainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	d, err := r.client.GetDomain(ctx, m.ProjectID.ValueString(), m.ServiceID.ValueString(), m.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Could not read the domain", err.Error())
		return
	}
	resp.Diagnostics.Append(m.set(ctx, d)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *customDomainResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m customDomainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	err := r.client.RemoveDomain(ctx, m.ProjectID.ValueString(), m.ServiceID.ValueString(), m.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Could not remove the domain", err.Error())
	}
}

func (r *customDomainResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importIDs(ctx, req, resp, "project_id", "service_id", "id")
}
