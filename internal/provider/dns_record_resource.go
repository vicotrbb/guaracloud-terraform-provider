// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vicotrbb/terraform-provider-guaracloud/internal/client"
)

var (
	_ resource.ResourceWithImportState    = &dnsRecordResource{}
	_ resource.ResourceWithValidateConfig = &dnsRecordResource{}
)

type dnsRecordResource struct{ resourceBase }

type dnsRecordModel struct {
	ID        types.String `tfsdk:"id"`
	ProjectID types.String `tfsdk:"project_id"`
	ZoneID    types.String `tfsdk:"zone_id"`
	Type      types.String `tfsdk:"type"`
	Name      types.String `tfsdk:"name"`
	Value     types.String `tfsdk:"value"`
	TTL       types.Int64  `tfsdk:"ttl"`
	Priority  types.Int64  `tfsdk:"priority"`
	Weight    types.Int64  `tfsdk:"weight"`
	Port      types.Int64  `tfsdk:"port"`
	Flags     types.Int64  `tfsdk:"flags"`
	Tag       types.String `tfsdk:"tag"`
}

// recordExtras lists what each record type needs besides the value.
var recordExtras = map[string][]string{
	"A": nil, "AAAA": nil, "CNAME": nil, "TXT": nil, "NS": nil,
	"MX":  {"priority"},
	"SRV": {"priority", "weight", "port"},
	"CAA": {"flags", "tag"},
}

// valueField returns the field of the data that holds the value of a record type.
func valueField(kind string, d *client.RecordData) **string {
	switch kind {
	case "A", "AAAA":
		return &d.Address
	case "CNAME", "SRV":
		return &d.Target
	case "MX":
		return &d.Exchange
	case "NS":
		return &d.Nameserver
	default:
		return &d.Value
	}
}

func (m *dnsRecordModel) record() client.DNSRecord {
	rec := client.DNSRecord{
		Type: m.Type.ValueString(),
		Name: m.Name.ValueString(),
		Data: client.RecordData{
			Priority: m.Priority.ValueInt64Pointer(),
			Weight:   m.Weight.ValueInt64Pointer(),
			Port:     m.Port.ValueInt64Pointer(),
			Flags:    m.Flags.ValueInt64Pointer(),
			Tag:      m.Tag.ValueStringPointer(),
		},
	}
	*valueField(rec.Type, &rec.Data) = m.Value.ValueStringPointer()
	if !m.TTL.IsUnknown() {
		rec.TTL = m.TTL.ValueInt64Pointer()
	}
	return rec
}

func (m *dnsRecordModel) set(r *client.DNSRecord) {
	m.ID = types.StringValue(r.ID)
	m.Type = types.StringValue(r.Type)
	m.Name = types.StringValue(r.Name)
	m.TTL = types.Int64PointerValue(r.TTL)
	m.Priority = types.Int64PointerValue(r.Data.Priority)
	m.Weight = types.Int64PointerValue(r.Data.Weight)
	m.Port = types.Int64PointerValue(r.Data.Port)
	m.Flags = types.Int64PointerValue(r.Data.Flags)
	m.Tag = types.StringPointerValue(r.Data.Tag)

	value := types.StringPointerValue(*valueField(r.Type, &r.Data))
	if r.Type == "AAAA" { // An IPv6 address has many spellings.
		a, errA := netip.ParseAddr(m.Value.ValueString())
		b, errB := netip.ParseAddr(value.ValueString())
		if errA == nil && errB == nil && a == b {
			return
		}
	}
	m.Value = value
}

func (r *dnsRecordResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dns_record"
}

func (r *dnsRecordResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	number := func(description string) schema.Int64Attribute {
		return schema.Int64Attribute{MarkdownDescription: description, Optional: true, Validators: []validator.Int64{int64validator.Between(0, 65535)}}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A record of a `guaracloud_dns_zone`.\n\n" +
			"To point a name at a Guara Cloud service, use `guaracloud_custom_domain` instead: it manages the record itself.",
		Attributes: map[string]schema.Attribute{
			"id":         idAttribute("Record ID."),
			"project_id": parentIDAttribute("ID of the project."),
			"zone_id":    parentIDAttribute("ID of the zone."),
			"type": schema.StringAttribute{
				MarkdownDescription: "`A`, `AAAA`, `CAA`, `CNAME`, `MX`, `NS`, `SRV` or `TXT`. Changing it creates a new resource.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{stringvalidator.OneOf("A", "AAAA", "CAA", "CNAME", "MX", "NS", "SRV", "TXT")},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Name relative to the zone, in lowercase: `@` for the domain itself, `www`, or `*` for a wildcard. Do not include the domain.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 253),
					stringvalidator.RegexMatches(canonicalName, canonicalNameMessage),
				},
			},
			"value": schema.StringAttribute{
				MarkdownDescription: "An IPv4 address for `A`, an IPv6 address for `AAAA`, the text for `TXT`, the property value for `CAA`, and a lowercase host name without a trailing dot for the other types. `.` means no server for `MX` and `SRV`.",
				Required:            true,
			},
			"ttl": schema.Int64Attribute{
				MarkdownDescription: "Time to live in seconds, from 60 to 86400. Records with the same name and type share it, so give them all the same value. When omitted, the record takes theirs, or 3600 if it is the first.",
				Optional:            true,
				Computed:            true,
				Validators:          []validator.Int64{int64validator.Between(60, 86400)},
			},
			"priority": number("Priority, for `MX` and `SRV`; lower goes first."),
			"weight":   number("Share among targets of the same priority, for `SRV`."),
			"port":     number("Port of the service, for `SRV`."),
			"flags": schema.Int64Attribute{
				MarkdownDescription: "For `CAA`: `0`, or `128` for critical.",
				Optional:            true,
				Validators:          []validator.Int64{int64validator.OneOf(0, 128)},
			},
			"tag": schema.StringAttribute{
				MarkdownDescription: "Property name for `CAA`, such as `issue`.",
				Optional:            true,
			},
		},
	}
}

func (r *dnsRecordResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m dnsRecordModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	needs, known := recordExtras[m.Type.ValueString()]
	if resp.Diagnostics.HasError() || !known {
		return
	}
	for name, v := range map[string]attr.Value{"priority": m.Priority, "weight": m.Weight, "port": m.Port, "flags": m.Flags, "tag": m.Tag} {
		if v.IsUnknown() {
			continue
		}
		needed, missing := slices.Contains(needs, name), v.IsNull()
		if needed && missing {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Missing record setting", m.Type.ValueString()+" records need "+strings.Join(needs, ", ")+".")
		}
		if !needed && !missing {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Invalid record setting", m.Type.ValueString()+" records do not take "+name+".")
		}
	}
}

// checkName explains the one normalization that validation cannot see: a name
// that includes the domain, which the API makes relative.
func checkName(want types.String, got *client.DNSRecord) error {
	if got.Name != want.ValueString() {
		return fmt.Errorf("the platform saved the name %q as %q. Use %q in the configuration", want.ValueString(), got.Name, got.Name)
	}
	return nil
}

func (r *dnsRecordResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m dnsRecordModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	rec, err := r.client.CreateDNSRecord(ctx, m.ProjectID.ValueString(), m.ZoneID.ValueString(), m.record())
	if err != nil {
		resp.Diagnostics.AddError("Could not create the DNS record", err.Error())
		return
	}
	if err := checkName(m.Name, rec); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "DNS record name is not relative to the zone", err.Error())
	}
	m.set(rec)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *dnsRecordResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m dnsRecordModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	rec, err := r.client.GetDNSRecord(ctx, m.ProjectID.ValueString(), m.ZoneID.ValueString(), m.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err == nil && rec.Type == "SERVICE" {
		err = fmt.Errorf("this record belongs to a custom domain; manage it with guaracloud_custom_domain")
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the DNS record", err.Error())
		return
	}
	m.set(rec)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *dnsRecordResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m dnsRecordModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	rec, err := r.client.UpdateDNSRecord(ctx, m.ProjectID.ValueString(), m.ZoneID.ValueString(), m.ID.ValueString(), m.record())
	if err != nil {
		resp.Diagnostics.AddError("Could not update the DNS record", err.Error())
		return
	}
	if err := checkName(m.Name, rec); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "DNS record name is not relative to the zone", err.Error())
	}
	m.set(rec)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *dnsRecordResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m dnsRecordModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteDNSRecord(ctx, m.ProjectID.ValueString(), m.ZoneID.ValueString(), m.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Could not delete the DNS record", err.Error())
	}
}

func (r *dnsRecordResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importIDs(ctx, req, resp, "project_id", "zone_id", "id")
}
