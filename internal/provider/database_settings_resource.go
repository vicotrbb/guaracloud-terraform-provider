// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vicotrbb/terraform-provider-guaracloud/internal/client"
)

var (
	_ resource.ResourceWithImportState      = &databaseSettingsResource{}
	_ resource.ResourceWithConfigValidators = &databaseSettingsResource{}
)

type databaseSettingsResource struct{ resourceBase }

type databaseSettingsModel struct {
	ProjectID         types.String            `tfsdk:"project_id"`
	ServiceID         types.String            `tfsdk:"service_id"`
	HAEnabled         types.Bool              `tfsdk:"ha_enabled"`
	VectorEnabled     types.Bool              `tfsdk:"vector_enabled"`
	CreateRoleEnabled types.Bool              `tfsdk:"create_role_enabled"`
	CreateDBEnabled   types.Bool              `tfsdk:"create_db_enabled"`
	BypassRLSEnabled  types.Bool              `tfsdk:"bypass_rls_enabled"`
	CreateUserEnabled types.Bool              `tfsdk:"create_user_enabled"`
	ProcessEnabled    types.Bool              `tfsdk:"process_enabled"`
	MaintenanceWindow *maintenanceWindowModel `tfsdk:"maintenance_window"`
	Pooler            *poolerModel            `tfsdk:"pooler"`
}

type maintenanceWindowModel struct {
	DayOfWeek types.Int64 `tfsdk:"day_of_week"`
	HourUTC   types.Int64 `tfsdk:"hour_utc"`
}

type poolerModel struct {
	PoolMode        types.String `tfsdk:"pool_mode"`
	DefaultPoolSize types.Int64  `tfsdk:"default_pool_size"`
	MaxClientConn   types.Int64  `tfsdk:"max_client_conn"`
}

// toggles pairs each switch with its name in the API.
func (m *databaseSettingsModel) toggles() map[string]*types.Bool {
	return map[string]*types.Bool{
		"ha_enabled":          &m.HAEnabled,
		"vector_enabled":      &m.VectorEnabled,
		"create_role_enabled": &m.CreateRoleEnabled,
		"create_db_enabled":   &m.CreateDBEnabled,
		"bypass_rls_enabled":  &m.BypassRLSEnabled,
		"create_user_enabled": &m.CreateUserEnabled,
		"process_enabled":     &m.ProcessEnabled,
	}
}

// databaseSettings converts everything the API reports.
func databaseSettings(projectID, serviceID types.String, d *client.ManagedDatabase) databaseSettingsModel {
	m := databaseSettingsModel{
		ProjectID: projectID, ServiceID: serviceID,
		HAEnabled:         types.BoolValue(d.HA.Enabled),
		CreateRoleEnabled: types.BoolPointerValue(d.Privileges.CreateRole),
		CreateDBEnabled:   types.BoolPointerValue(d.Privileges.CreateDB),
		BypassRLSEnabled:  types.BoolPointerValue(d.Privileges.BypassRLS),
		CreateUserEnabled: types.BoolPointerValue(d.Privileges.CreateUser),
		ProcessEnabled:    types.BoolPointerValue(d.Privileges.Process),
	}
	for _, e := range d.Extensions {
		if e.Name == "vector" {
			// Enabled is null while the database cannot be checked.
			m.VectorEnabled = types.BoolPointerValue(e.Enabled)
			if e.Enabled == nil {
				m.VectorEnabled = types.BoolPointerValue(e.Desired)
			}
		}
	}
	if w := d.MaintenanceWindow; w != nil {
		m.MaintenanceWindow = &maintenanceWindowModel{DayOfWeek: types.Int64Value(w.DayOfWeek), HourUTC: types.Int64Value(w.HourUTC)}
	}
	if p := d.Pooler; p != nil {
		m.Pooler = &poolerModel{
			PoolMode:        types.StringPointerValue(p.PoolMode),
			DefaultPoolSize: types.Int64Value(p.DefaultPoolSize),
			MaxClientConn:   types.Int64Value(p.MaxClientConn),
		}
	}
	return m
}

// onlyManaged clears the settings that the other model does not manage.
func (m *databaseSettingsModel) onlyManaged(by *databaseSettingsModel) {
	managed := by.toggles()
	for name, v := range m.toggles() {
		if managed[name].IsNull() {
			*v = types.BoolNull()
		}
	}
	if by.MaintenanceWindow == nil {
		m.MaintenanceWindow = nil
	}
	if by.Pooler == nil {
		m.Pooler = nil
	}
}

func (m *databaseSettingsModel) equal(o *databaseSettingsModel) bool {
	other := o.toggles()
	for name, v := range m.toggles() {
		if !v.Equal(*other[name]) {
			return false
		}
	}
	return equalPointers(m.MaintenanceWindow, o.MaintenanceWindow) && equalPointers(m.Pooler, o.Pooler)
}

func equalPointers[T comparable](a, b *T) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}

func (r *databaseSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_database_settings"
}

func (r *databaseSettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	toggle := func(description string) schema.BoolAttribute {
		return schema.BoolAttribute{MarkdownDescription: description, Optional: true}
	}
	size := func(description string) schema.Int64Attribute {
		return schema.Int64Attribute{MarkdownDescription: description, Required: true, Validators: []validator.Int64{int64validator.AtLeast(1)}}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Settings of a managed PostgreSQL, MySQL or SQL Server database created with `guaracloud_catalog_service`.\n\n" +
			"Only the settings you write are managed. Removing a setting, or destroying this resource, leaves the database as it is. Settings that do not apply to the type of the database are refused.",
		Attributes: map[string]schema.Attribute{
			"project_id":          parentIDAttribute("ID of the project."),
			"service_id":          parentIDAttribute("ID of the database service."),
			"ha_enabled":          toggle("High availability: a standby instance takes over if the primary fails. Uses more of the resources of your plan. Not available for SQL Server."),
			"vector_enabled":      toggle("PostgreSQL: the pgvector extension."),
			"create_role_enabled": toggle("PostgreSQL 16 or later: the database user can create roles (`CREATEROLE`)."),
			"create_db_enabled":   toggle("The database user can create other databases."),
			"bypass_rls_enabled":  toggle("PostgreSQL: the database user ignores row-level security policies (`BYPASSRLS`)."),
			"create_user_enabled": toggle("MySQL and SQL Server: the database user can create users or logins."),
			"process_enabled":     toggle("MySQL and SQL Server: the database user can see server-wide activity, such as the queries of every session."),
			"maintenance_window": schema.SingleNestedAttribute{
				MarkdownDescription: "Weekly one-hour window in which pending minor updates are applied.",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"day_of_week": schema.Int64Attribute{
						MarkdownDescription: "Day of the week, from 0 (Sunday) to 6 (Saturday).",
						Required:            true,
						Validators:          []validator.Int64{int64validator.Between(0, 6)},
					},
					"hour_utc": schema.Int64Attribute{
						MarkdownDescription: "Starting hour in UTC, from 0 to 23.",
						Required:            true,
						Validators:          []validator.Int64{int64validator.Between(0, 23)},
					},
				},
			},
			"pooler": schema.SingleNestedAttribute{
				MarkdownDescription: "Connection pooler, within the limits of your plan. Not available for SQL Server.",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"pool_mode": schema.StringAttribute{
						MarkdownDescription: "`transaction` or `session`. Required for PostgreSQL; leave it out for MySQL.",
						Optional:            true,
						Validators:          []validator.String{stringvalidator.OneOf("transaction", "session")},
					},
					"default_pool_size": size("Server connections kept per user and database."),
					"max_client_conn":   size("Most client connections the pooler accepts."),
				},
			},
		},
	}
}

func (r *databaseSettingsResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	settings := []path.Expression{path.MatchRoot("maintenance_window"), path.MatchRoot("pooler")}
	for name := range (&databaseSettingsModel{}).toggles() {
		settings = append(settings, path.MatchRoot(name))
	}
	return []resource.ConfigValidator{resourcevalidator.AtLeastOneOf(settings...)}
}

// apply sends what differs between the models and waits until the database
// reports it, because the platform applies settings in the background.
func (r *databaseSettingsResource) apply(ctx context.Context, plan, state *databaseSettingsModel) error {
	projectID, serviceID := plan.ProjectID.ValueString(), plan.ServiceID.ValueString()
	unlock := r.client.Lock(serviceID)
	defer unlock()

	body, current := client.Fields{}, state.toggles()
	for name, v := range plan.toggles() {
		if !v.IsNull() && !v.Equal(*current[name]) {
			body[name] = v.ValueBool()
		}
	}
	if w := plan.MaintenanceWindow; w != nil && !equalPointers(w, state.MaintenanceWindow) {
		body["maintenance_window"] = client.MaintenanceWindow{DayOfWeek: w.DayOfWeek.ValueInt64(), HourUTC: w.HourUTC.ValueInt64()}
	}
	if p := plan.Pooler; p != nil && !equalPointers(p, state.Pooler) {
		body["pooler"] = client.Pooler{PoolMode: p.PoolMode.ValueStringPointer(), DefaultPoolSize: p.DefaultPoolSize.ValueInt64(), MaxClientConn: p.MaxClientConn.ValueInt64()}
	}
	if len(body) == 0 {
		return nil
	}
	if err := r.client.UpdateManagedDatabase(ctx, projectID, serviceID, body); err != nil {
		return err
	}
	return r.client.Poll(ctx, "the database settings to be applied", func() (bool, error) {
		d, err := r.client.GetManagedDatabase(ctx, projectID, serviceID)
		if err != nil {
			return false, err
		}
		got := databaseSettings(plan.ProjectID, plan.ServiceID, d)
		got.onlyManaged(plan)
		return got.equal(plan), nil
	})
}

func (r *databaseSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan databaseSettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	if err := r.apply(ctx, &plan, &databaseSettingsModel{}); err != nil {
		resp.Diagnostics.AddError("Could not change the database settings", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *databaseSettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state databaseSettingsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	d, err := r.client.GetManagedDatabase(ctx, state.ProjectID.ValueString(), state.ServiceID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the database settings", err.Error())
		return
	}
	got := databaseSettings(state.ProjectID, state.ServiceID, d)
	// This resource always manages something, except right after an import.
	if !state.equal(&databaseSettingsModel{}) {
		got.onlyManaged(&state)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, got)...)
}

func (r *databaseSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state databaseSettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	if err := r.apply(ctx, &plan, &state); err != nil {
		resp.Diagnostics.AddError("Could not change the database settings", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// Delete only forgets the settings: the database keeps them.
func (r *databaseSettingsResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *databaseSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importIDs(ctx, req, resp, "project_id", "service_id")
}
