// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vicotrbb/terraform-provider-guaracloud/internal/client"
)

var _ resource.ResourceWithImportState = &projectResource{}

type projectResource struct{ resourceBase }

type projectModel struct {
	ID           types.String `tfsdk:"id"`
	Name         types.String `tfsdk:"name"`
	Description  types.String `tfsdk:"description"`
	DeployRegion types.String `tfsdk:"deploy_region"`
	Slug         types.String `tfsdk:"slug"`
	CreatedAt    types.String `tfsdk:"created_at"`
}

func (m *projectModel) set(p *client.Project) {
	m.ID = types.StringValue(p.ID)
	m.Name = types.StringValue(p.Name)
	m.Description = emptyToNull(p.Description)
	m.DeployRegion = types.StringValue(p.DeployRegion)
	m.Slug = types.StringValue(p.Slug)
	m.CreatedAt = types.StringValue(p.CreatedAt)
}

func (r *projectResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (r *projectResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A project, the isolated space that holds services, databases, volumes and DNS zones.\n\n" +
			"~> **Destroying a project deletes everything in it**, including services and data that Terraform does not manage. Consider `lifecycle { prevent_destroy = true }` for production.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute("Project ID."),
			"name": schema.StringAttribute{
				MarkdownDescription: "Project name, 3 to 40 characters, unique among your projects.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(3, 40)},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "Description, up to 500 characters.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 500)},
			},
			"deploy_region": schema.StringAttribute{
				MarkdownDescription: "Region where the project runs. Defaults to `br-gru` (São Paulo), the only region today. Changing it creates a new project.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("br-gru"),
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"slug": schema.StringAttribute{
				MarkdownDescription: "URL-friendly name, unique per account. The `guara` CLI takes it.",
				Computed:            true,
			},
			"created_at": idAttribute("When the project was created."),
		},
	}
}

func (r *projectResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	body := client.Fields{"name": m.Name.ValueString(), "deploy_region": m.DeployRegion.ValueString()}
	if !m.Description.IsNull() {
		body["description"] = m.Description.ValueString()
	}
	p, err := r.client.CreateProject(ctx, body)
	if err != nil {
		resp.Diagnostics.AddError("Could not create the project", err.Error())
		return
	}
	m.set(p)
	// Saved before waiting, so that a failure does not lose track of the project.
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)

	err = r.client.Poll(ctx, "the project to become active", func() (bool, error) {
		p, err := r.client.GetProject(ctx, m.ID.ValueString())
		if err != nil {
			return false, err
		}
		if p.Status == "failed" {
			return false, errors.New("the platform could not provision the project")
		}
		return p.Status == "active", nil
	})
	if err != nil {
		resp.Diagnostics.AddError("The project did not become active", err.Error())
	}
}

func (r *projectResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	p, err := r.client.GetProject(ctx, m.ID.ValueString())
	if client.IsNotFound(err) || (err == nil && isDeleted(p.Status)) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the project", err.Error())
		return
	}
	m.set(p)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *projectResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	p, err := r.client.UpdateProject(ctx, plan.ID.ValueString(), client.Fields{
		"name":        plan.Name.ValueString(),
		"description": plan.Description.ValueString(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Could not update the project", err.Error())
		return
	}
	plan.set(p)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *projectResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	err := r.client.DeleteProject(ctx, m.ID.ValueString())
	if err == nil {
		err = waitGone(ctx, r.client, "the project", func() (string, error) {
			p, err := r.client.GetProject(ctx, m.ID.ValueString())
			if err != nil {
				return "", err
			}
			return p.Status, nil
		})
	}
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Could not delete the project", err.Error())
	}
}

func (r *projectResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
