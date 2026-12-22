// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"regexp"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vicotrbb/terraform-provider-guaracloud/internal/client"
)

var _ resource.ResourceWithImportState = &volumeAttachmentResource{}

type volumeAttachmentResource struct{ resourceBase }

type volumeAttachmentModel struct {
	ProjectID types.String `tfsdk:"project_id"`
	VolumeID  types.String `tfsdk:"volume_id"`
	ServiceID types.String `tfsdk:"service_id"`
	MountPath types.String `tfsdk:"mount_path"`
}

func (r *volumeAttachmentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_volume_attachment"
}

func (r *volumeAttachmentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Mounts a `guaracloud_volume` in a `guaracloud_service`, which redeploys the service. A volume is attached to one service at a time, and the service cannot use autoscaling.\n\n" +
			"Destroying this resource detaches the volume and keeps its data.",
		Attributes: map[string]schema.Attribute{
			"project_id": parentIDAttribute("ID of the project."),
			"volume_id":  parentIDAttribute("ID of the volume."),
			"service_id": schema.StringAttribute{
				MarkdownDescription: "ID of the service. Changing it moves the volume, with its data, to the other service.",
				Required:            true,
			},
			"mount_path": schema.StringAttribute{
				MarkdownDescription: "Absolute directory where the service sees the volume, such as `/data`. System directories, `/app` and `/tmp` are reserved.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthAtMost(500),
					stringvalidator.RegexMatches(regexp.MustCompile(`^/.*[^/]$`), "must be an absolute path without a trailing slash"),
				},
			},
		},
	}
}

// mount attaches or moves the volume and waits for the service to run with it.
func (r *volumeAttachmentResource) mount(ctx context.Context, m *volumeAttachmentModel, action string) error {
	projectID, volumeID, serviceID := m.ProjectID.ValueString(), m.VolumeID.ValueString(), m.ServiceID.ValueString()
	unlock := r.client.Lock(serviceID)
	defer unlock()
	if _, err := waitSettled(ctx, r.client, projectID, serviceID); err != nil {
		return err
	}
	err := r.client.VolumeAction(ctx, projectID, volumeID, action, client.Fields{"service_id": serviceID, "mount_path": m.MountPath.ValueString()})
	if err != nil {
		return err
	}
	_, err = waitVolume(ctx, r.client, projectID, volumeID, "the volume to be attached", func(v *client.Volume) bool {
		a := v.Attachment
		return v.Status == "attached" && a != nil && a.Status == "attached" && a.ServiceID == serviceID && a.MountPath == m.MountPath.ValueString()
	})
	if err != nil {
		return err
	}
	_, err = waitSettled(ctx, r.client, projectID, serviceID)
	return err
}

func (r *volumeAttachmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m volumeAttachmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	if err := r.mount(ctx, &m, "attach"); err != nil {
		resp.Diagnostics.AddError("Could not attach the volume", err.Error())
		// The platform may hold a failed attachment, which Delete can undo. The
		// wait may have used up the timeout.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if v, err := r.client.GetVolume(ctx, m.ProjectID.ValueString(), m.VolumeID.ValueString()); err != nil || v.Attachment == nil || v.Attachment.ServiceID != m.ServiceID.ValueString() {
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *volumeAttachmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m volumeAttachmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.client.GetVolume(ctx, m.ProjectID.ValueString(), m.VolumeID.ValueString())
	if client.IsNotFound(err) || (err == nil && (v.Attachment == nil || v.Attachment.Status == "detaching")) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the volume", err.Error())
		return
	}
	if v.Status == "failed" || v.Attachment.Status == "failed" {
		resp.Diagnostics.AddWarning("The volume is not mounted", "The last attachment of volume "+v.Name+" failed. Run `terraform taint` on this resource to detach the volume and attach it again.")
	}
	m.ServiceID = types.StringValue(v.Attachment.ServiceID)
	m.MountPath = types.StringValue(v.Attachment.MountPath)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *volumeAttachmentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m volumeAttachmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	action := "move"
	v, err := r.client.GetVolume(ctx, m.ProjectID.ValueString(), m.VolumeID.ValueString())
	if err == nil && v.Attachment == nil {
		action = "attach" // Detached when its old service was deleted.
	}
	if err := r.mount(ctx, &m, action); err != nil {
		resp.Diagnostics.AddError("Could not move the volume", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *volumeAttachmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m volumeAttachmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	projectID, volumeID, serviceID := m.ProjectID.ValueString(), m.VolumeID.ValueString(), m.ServiceID.ValueString()
	unlock := r.client.Lock(serviceID)
	defer unlock()

	v, err := r.client.GetVolume(ctx, projectID, volumeID)
	if err == nil && v.Attachment != nil {
		err = detachVolume(ctx, r.client, projectID, volumeID, serviceID)
	}
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Could not detach the volume", err.Error())
	}
}

// detachVolume detaches a volume and waits for its service to run without it.
func detachVolume(ctx context.Context, c *client.Client, projectID, volumeID, serviceID string) error {
	if err := c.VolumeAction(ctx, projectID, volumeID, "detach", nil); err != nil {
		return err
	}
	if _, err := waitVolume(ctx, c, projectID, volumeID, "the volume to be detached", func(v *client.Volume) bool { return v.Status == "ready" }); err != nil {
		return err
	}
	_, err := waitSettled(ctx, c, projectID, serviceID)
	return err
}

func (r *volumeAttachmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importIDs(ctx, req, resp, "project_id", "volume_id")
}
