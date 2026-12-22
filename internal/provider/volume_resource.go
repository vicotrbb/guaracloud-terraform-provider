// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vicotrbb/terraform-provider-guaracloud/internal/client"
)

var (
	_ resource.ResourceWithImportState = &volumeResource{}
	_ resource.ResourceWithModifyPlan  = &volumeResource{}
)

type volumeResource struct{ resourceBase }

type volumeModel struct {
	ID          types.String `tfsdk:"id"`
	ProjectID   types.String `tfsdk:"project_id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	SizeMi      types.Int64  `tfsdk:"size_mi"`
	Slug        types.String `tfsdk:"slug"`
}

func (m *volumeModel) set(v *client.Volume) {
	m.ID = types.StringValue(v.ID)
	m.Name = types.StringValue(v.Name)
	m.Description = emptyToNull(v.Description)
	m.SizeMi = types.Int64Value(v.SizeMi)
	m.Slug = types.StringValue(v.Slug)
}

// waitVolume waits until done, and fails if the last change of the volume did.
func waitVolume(ctx context.Context, c *client.Client, projectID, id, what string, done func(*client.Volume) bool) (*client.Volume, error) {
	var v *client.Volume
	err := c.Poll(ctx, what, func() (_ bool, err error) {
		if v, err = c.GetVolume(ctx, projectID, id); err != nil {
			return false, err
		}
		if v.Status == "failed" {
			return false, errors.New("the last change of the volume failed. See the volume in the dashboard")
		}
		return done(v), nil
	})
	return v, err
}

func volumeSettled(v *client.Volume) bool { return v.Status == "ready" || v.Status == "attached" }

func (r *volumeResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_volume"
}

func (r *volumeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A persistent volume of a project. Mount it in a service with `guaracloud_volume_attachment`.\n\n" +
			"~> **Destroying a volume deletes the data in it.** Consider `lifecycle { prevent_destroy = true }`.",
		Attributes: map[string]schema.Attribute{
			"id":         idAttribute("Volume ID."),
			"project_id": parentIDAttribute("ID of the project."),
			"name": schema.StringAttribute{
				MarkdownDescription: "Volume name, 3 to 80 characters, unique in the project.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(3, 80),
					stringvalidator.RegexMatches(serviceName, `must not contain /, \, < or >`),
				},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "Description, up to 500 characters.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 500)},
			},
			"size_mi": schema.Int64Attribute{
				MarkdownDescription: "Size in MiB, at least 128 and within your plan. It can grow but never shrink.",
				Required:            true,
				Validators:          []validator.Int64{int64validator.AtLeast(128)},
			},
			"slug": schema.StringAttribute{
				MarkdownDescription: "Short name derived from the name. The `guara` CLI takes it.",
				Computed:            true,
			},
		},
	}
}

func (r *volumeResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	refuseShrink(ctx, req, resp, "size_mi", "project_id")
}

func (r *volumeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m volumeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	body := client.Fields{"name": m.Name.ValueString(), "size_mi": m.SizeMi.ValueInt64()}
	if !m.Description.IsNull() {
		body["description"] = m.Description.ValueString()
	}
	v, err := r.client.CreateVolume(ctx, m.ProjectID.ValueString(), body)
	if err != nil {
		resp.Diagnostics.AddError("Could not create the volume", err.Error())
		return
	}
	m.set(v)
	// Saved before waiting, so that a failure does not lose track of the volume.
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	if _, err := waitVolume(ctx, r.client, m.ProjectID.ValueString(), v.ID, "the volume to be ready", volumeSettled); err != nil {
		resp.Diagnostics.AddError("The volume is not ready", err.Error())
	}
}

func (r *volumeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m volumeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.client.GetVolume(ctx, m.ProjectID.ValueString(), m.ID.ValueString())
	if client.IsNotFound(err) || (err == nil && isDeleted(v.Status)) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the volume", err.Error())
		return
	}
	m.set(v)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *volumeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state volumeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	projectID, id := plan.ProjectID.ValueString(), plan.ID.ValueString()
	unlock := r.client.Lock(id)
	defer unlock()

	if !plan.Name.Equal(state.Name) || !plan.Description.Equal(state.Description) {
		err := r.client.UpdateVolume(ctx, projectID, id, client.Fields{"name": plan.Name.ValueString(), "description": plan.Description.ValueStringPointer()})
		if err != nil {
			resp.Diagnostics.AddError("Could not update the volume", err.Error())
			return
		}
		// Saved now, so that a failed resize does not hide it.
		state.Name, state.Description = plan.Name, plan.Description
		resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
	}
	want := plan.SizeMi.ValueInt64()
	if want > state.SizeMi.ValueInt64() {
		if err := r.client.VolumeAction(ctx, projectID, id, "resize", client.Fields{"size_mi": want}); err != nil {
			resp.Diagnostics.AddError("Could not resize the volume", err.Error())
			return
		}
	}
	v, err := waitVolume(ctx, r.client, projectID, id, "the volume to be resized", func(v *client.Volume) bool {
		return volumeSettled(v) && v.SizeMi >= want
	})
	if err != nil {
		resp.Diagnostics.AddError("The volume was not resized", err.Error())
		return
	}
	plan.set(v)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *volumeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m volumeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	projectID, id := m.ProjectID.ValueString(), m.ID.ValueString()
	err := r.client.DeleteVolume(ctx, projectID, id)
	if err == nil {
		err = waitGone(ctx, r.client, "the volume", func() (string, error) {
			v, err := r.client.GetVolume(ctx, projectID, id)
			if err != nil {
				return "", err
			}
			if v.Status == "failed" {
				return "", errors.New("the platform could not delete the volume")
			}
			return v.Status, nil
		})
	}
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Could not delete the volume", err.Error())
	}
}

func (r *volumeResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importIDs(ctx, req, resp, "project_id", "id")
}
