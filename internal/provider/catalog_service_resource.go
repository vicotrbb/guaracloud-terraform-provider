// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vicotrbb/terraform-provider-guaracloud/internal/client"
)

var (
	_ resource.ResourceWithImportState = &catalogServiceResource{}
	_ resource.ResourceWithModifyPlan  = &catalogServiceResource{}
)

type catalogServiceResource struct{ resourceBase }

type catalogServiceModel struct {
	ID                  types.String   `tfsdk:"id"`
	ProjectID           types.String   `tfsdk:"project_id"`
	Name                types.String   `tfsdk:"name"`
	CatalogSlug         types.String   `tfsdk:"catalog_slug"`
	Version             types.String   `tfsdk:"version"`
	StorageSizeGi       types.Int64    `tfsdk:"storage_size_gi"`
	UserConfig          types.Map      `tfsdk:"user_config"`
	LicenseTermsVersion types.String   `tfsdk:"license_terms_version"`
	Slug                types.String   `tfsdk:"slug"`
	PrivateAddress      types.String   `tfsdk:"private_address"`
	Timeouts            timeouts.Value `tfsdk:"timeouts"`
}

func (r *catalogServiceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_catalog_service"
}

func (r *catalogServiceResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A service from the catalog: a database such as PostgreSQL or MySQL, a cache, a queue or a tool. Read its connection details with the `guaracloud_catalog_service_credentials` data source.\n\n" +
			"~> **Destroying a catalog service deletes its data.** Consider `lifecycle { prevent_destroy = true }` for production databases.",
		Attributes: map[string]schema.Attribute{
			"id":         idAttribute("Service ID."),
			"project_id": parentIDAttribute("ID of the project."),
			"name": schema.StringAttribute{
				MarkdownDescription: "Service name, 3 to 40 characters.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(3, 40)},
			},
			"catalog_slug": schema.StringAttribute{
				MarkdownDescription: "Slug of the catalog item, such as `postgres`, `mysql`, `redis` or `rabbitmq`. Run `guara catalog list` to see all. Changing it creates a new service, **without the data**.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"version": schema.StringAttribute{
				MarkdownDescription: "Version tag from the catalog item, such as `17-alpine`. Defaults to the default version when the service is created. Some changes, such as a major database upgrade, cannot be done in place, and the platform refuses them. The platform may run a tag under a name of its own, so changes made outside Terraform are not detected, and an import may not find the tag. In that case, setting the version only records it, and later changes are applied.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 50)},
			},
			"storage_size_gi": schema.Int64Attribute{
				MarkdownDescription: "Persistent storage in GiB, up to 50. Defaults to the size of the catalog item. It can grow but never shrink.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
				Validators:          []validator.Int64{int64validator.Between(1, 50)},
			},
			"user_config": schema.MapAttribute{
				MarkdownDescription: "Settings of the catalog item, such as `databaseName` for PostgreSQL; see the `guaracloud_catalog_item` data source. Numbers and booleans are written as they are and sent with the right type. A setting you remove keeps its last value, and changes made outside Terraform are not detected.",
				ElementType:         types.StringType,
				Optional:            true,
				Sensitive:           true,
				Validators:          []validator.Map{mapvalidator.NoNullValues()},
			},
			"license_terms_version": schema.StringAttribute{
				MarkdownDescription: "Version of the third-party license terms you accept, for items that have them. Only used when the service is created.",
				Optional:            true,
			},
			"slug": idAttribute("Host name inside the project."),
			"private_address": schema.StringAttribute{
				MarkdownDescription: "Address other services of the project use, as `<slug>:<port>`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"timeouts": timeouts.Attributes(ctx, timeouts.Opts{Create: true, Update: true, Delete: true}),
		},
	}
}

func (r *catalogServiceResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	refuseShrink(ctx, req, resp, "storage_size_gi", "project_id", "catalog_slug")
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var before, after types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("version"), &before)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("version"), &after)...)
	if before.IsNull() && !after.IsNull() && !after.IsUnknown() {
		resp.Diagnostics.AddAttributeWarning(path.Root("version"), "The version is only recorded",
			"The version tag of this service is unknown since it was imported. Terraform saves the configured tag without changing the service. Make sure that it is the one that runs.")
	}
}

// refuseShrink fails the plan when a size goes down, unless one of the
// attributes in replacedBy already replaces the object. Replacing it for the
// size would work, but it would also delete the data.
func refuseShrink(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse, attr string, replacedBy ...string) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || changes(ctx, req, &resp.Diagnostics, replacedBy...) {
		return
	}
	var before, after types.Int64
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root(attr), &before)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root(attr), &after)...)
	if !after.IsNull() && !after.IsUnknown() && after.ValueInt64() < before.ValueInt64() {
		resp.Diagnostics.AddAttributeError(path.Root(attr), "Storage cannot shrink",
			fmt.Sprintf("The current size is %d and the new one is %d. To start over with less storage, and lose the data, run `terraform taint` on this resource first.", before.ValueInt64(), after.ValueInt64()))
	}
}

// userConfig converts the settings to the types of the catalog item, leaving
// out those that did not change.
func (r *catalogServiceResource) userConfig(ctx context.Context, slug string, want, current types.Map) (map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	after, before := map[string]string{}, map[string]string{}
	diags.Append(want.ElementsAs(ctx, &after, false)...)
	diags.Append(current.ElementsAs(ctx, &before, false)...)
	out := map[string]any{}
	for k, v := range after {
		if old, ok := before[k]; !ok || old != v {
			out[k] = v
		}
	}
	if len(out) == 0 || diags.HasError() {
		return out, diags
	}
	item, err := r.client.GetCatalogItem(ctx, slug)
	if err != nil {
		diags.AddError("Could not read the catalog item", err.Error())
		return nil, diags
	}
	for _, c := range item.UserConfig {
		v, ok := out[c.Key].(string)
		if !ok {
			continue
		}
		var parsed any
		switch c.Type {
		case "number":
			parsed, err = strconv.ParseFloat(v, 64)
		case "boolean":
			parsed, err = strconv.ParseBool(v)
		default:
			continue
		}
		if err != nil {
			diags.AddAttributeError(path.Root("user_config").AtMapKey(c.Key), "Invalid setting", "This setting must be a "+c.Type+".")
			continue
		}
		out[c.Key] = parsed
	}
	return out, diags
}

func (m *catalogServiceModel) set(s *client.Service) {
	m.Name = types.StringValue(s.Name)
	m.Slug = types.StringValue(s.Slug)
	m.PrivateAddress = types.StringValue(s.Slug)
	if e := s.Endpoint("private"); e != nil {
		m.PrivateAddress = types.StringValue(e.URL)
	}
	m.StorageSizeGi = types.Int64Null()
	if s.Storage.SizeMi != nil {
		m.StorageSizeGi = types.Int64Value(*s.Storage.SizeMi / 1024)
	}
	// The configured tag stays, because a managed database reports a name of its
	// own, such as managed-17.
	if m.Version.IsUnknown() {
		m.Version = types.StringNull()
	}
	if s.CatalogSlug != nil {
		m.CatalogSlug = types.StringValue(*s.CatalogSlug)
	}
}

// wait polls until a catalog service runs and satisfies done.
func (r *catalogServiceResource) wait(ctx context.Context, m *catalogServiceModel, done func(*client.Service) bool) (*client.Service, error) {
	var s *client.Service
	start := time.Now()
	err := r.client.Poll(ctx, "the catalog service to be ready", func() (_ bool, err error) {
		if s, err = r.client.GetService(ctx, m.ProjectID.ValueString(), m.ID.ValueString()); err != nil {
			return false, err
		}
		if s.Status == "failed" {
			// The change may be what repairs it, and starts in the background.
			if time.Since(start) < 4*r.client.PollInterval {
				return false, nil
			}
			return false, fmt.Errorf("the service failed (health: %s). See its logs in the dashboard", s.HealthStatus)
		}
		return s.Settled() && done(s), nil
	})
	return s, err
}

func (r *catalogServiceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan catalogServiceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, diags := plan.Timeouts.Create(ctx, serviceTimeout)
	resp.Diagnostics.Append(diags...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	body := client.Fields{"name": plan.Name.ValueString(), "catalog_slug": plan.CatalogSlug.ValueString()}
	config, diags := r.userConfig(ctx, plan.CatalogSlug.ValueString(), plan.UserConfig, types.MapNull(types.StringType))
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if len(config) > 0 {
		body["user_config"] = config
	}
	if plan.Version.IsUnknown() { // Chosen here to know the tag, which the API may not report.
		item, err := r.client.GetCatalogItem(ctx, plan.CatalogSlug.ValueString())
		if err != nil {
			resp.Diagnostics.AddError("Could not read the catalog item", err.Error())
			return
		}
		for _, v := range item.Versions {
			if v.Default {
				plan.Version = types.StringValue(v.Tag)
			}
		}
	}
	if !plan.Version.IsUnknown() {
		body["version"] = plan.Version.ValueString()
	}
	if !plan.StorageSizeGi.IsUnknown() {
		body["storage_size_gi"] = plan.StorageSizeGi.ValueInt64()
	}
	if !plan.LicenseTermsVersion.IsNull() {
		body["license_terms_version"] = plan.LicenseTermsVersion.ValueString()
	}
	s, err := r.client.CreateCatalogService(ctx, plan.ProjectID.ValueString(), body)
	if err != nil {
		resp.Diagnostics.AddError("Could not create the catalog service", err.Error())
		return
	}
	plan.ID = types.StringValue(s.ID)
	// Saved before waiting, so that a failure does not lose track of the service.
	created := plan
	created.set(s)
	resp.Diagnostics.Append(resp.State.Set(ctx, created)...)

	s, err = r.wait(ctx, &plan, func(*client.Service) bool { return true })
	if err != nil {
		resp.Diagnostics.AddError("The catalog service was created but is not running", err.Error())
		return
	}
	plan.set(s)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *catalogServiceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m catalogServiceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	s, err := r.client.GetService(ctx, m.ProjectID.ValueString(), m.ID.ValueString())
	if client.IsNotFound(err) || (err == nil && isDeleted(s.Status)) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the catalog service", err.Error())
		return
	}
	if s.BuildMethod != "catalog" {
		resp.Diagnostics.AddError("Not a catalog service", "This is an application service; manage it with guaracloud_service.")
		return
	}
	if m.Name.IsNull() { // Import.
		if len(s.CatalogConfig) > 0 {
			config := map[string]string{}
			for k, v := range s.CatalogConfig {
				config[k] = fmt.Sprint(v)
			}
			var diags diag.Diagnostics
			m.UserConfig, diags = types.MapValueFrom(ctx, types.StringType, config)
			resp.Diagnostics.Append(diags...)
		}
		if s.CatalogSlug != nil && s.CatalogVersion != nil {
			item, err := r.client.GetCatalogItem(ctx, *s.CatalogSlug)
			if err != nil {
				resp.Diagnostics.AddError("Could not read the catalog item", err.Error())
				return
			}
			for _, v := range item.Versions {
				if v.Tag == *s.CatalogVersion {
					m.Version = types.StringValue(v.Tag)
				}
			}
		}
	}
	m.set(s)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *catalogServiceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state catalogServiceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, diags := plan.Timeouts.Update(ctx, serviceTimeout)
	resp.Diagnostics.Append(diags...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	projectID, id := plan.ProjectID.ValueString(), plan.ID.ValueString()
	unlock := r.client.Lock(id)
	defer unlock()

	// Each change is saved as soon as it is accepted, so that a failure in a
	// later one does not hide it.
	save := func() { resp.Diagnostics.Append(resp.State.Set(ctx, state)...) }

	if !plan.Name.Equal(state.Name) {
		if err := r.client.UpdateService(ctx, projectID, id, "", client.Fields{"name": plan.Name.ValueString()}); err != nil {
			resp.Diagnostics.AddError("Could not rename the catalog service", err.Error())
			return
		}
		state.Name = plan.Name
		save()
	}
	change := client.Fields{}
	if !plan.Version.IsUnknown() && !state.Version.IsNull() && !plan.Version.Equal(state.Version) {
		change["version"] = plan.Version.ValueString()
	}
	config, diags := r.userConfig(ctx, plan.CatalogSlug.ValueString(), plan.UserConfig, state.UserConfig)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if len(config) > 0 {
		change["user_config"] = config
	}
	if len(change) > 0 {
		if err := r.client.UpdateCatalogService(ctx, projectID, id, change); err != nil {
			resp.Diagnostics.AddError("Could not update the catalog service", err.Error())
			return
		}
		state.UserConfig = plan.UserConfig
		if !plan.Version.IsUnknown() {
			state.Version = plan.Version
		}
		save()
		if err := r.settle(ctx, &plan); err != nil {
			resp.Diagnostics.AddError("The change was accepted but the catalog service is not running", err.Error())
			return
		}
	}
	enough := func(*client.Service) bool { return true }
	if want := plan.StorageSizeGi; !want.IsUnknown() && !want.IsNull() && !want.Equal(state.StorageSizeGi) {
		if err := r.client.ResizeCatalogService(ctx, projectID, id, want.ValueInt64()); err != nil {
			resp.Diagnostics.AddError("Could not resize the catalog service", err.Error())
			return
		}
		enough = func(s *client.Service) bool {
			return s.Storage.SizeMi != nil && *s.Storage.SizeMi >= want.ValueInt64()*1024
		}
	}
	s, err := r.wait(ctx, &plan, enough)
	if err != nil {
		resp.Diagnostics.AddError("The catalog service is not ready", err.Error())
		return
	}
	plan.set(s)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// settle waits for a change that the platform applies in the background. The
// API has no operation to follow, so the service must be ready several times in
// a row, which gives the change time to start.
func (r *catalogServiceResource) settle(ctx context.Context, m *catalogServiceModel) error {
	ready := 0
	_, err := r.wait(ctx, m, func(*client.Service) bool { ready++; return ready >= 4 })
	return err
}

func (r *catalogServiceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m catalogServiceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, diags := m.Timeouts.Delete(ctx, serviceTimeout)
	resp.Diagnostics.Append(diags...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	projectID, id := m.ProjectID.ValueString(), m.ID.ValueString()
	err := r.client.DeleteCatalogService(ctx, projectID, id)
	if err == nil {
		err = waitServiceGone(ctx, r.client, projectID, id)
	}
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Could not delete the catalog service", err.Error())
	}
}

func (r *catalogServiceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importIDs(ctx, req, resp, "project_id", "id")
}
