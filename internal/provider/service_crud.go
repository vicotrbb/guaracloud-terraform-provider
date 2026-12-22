// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vicotrbb/terraform-provider-guaracloud/internal/client"
)

// undeployedKey marks, in the private state, a service that has settings the
// platform accepted but did not deploy. Without it the next plan would be empty,
// because the API already reports those settings.
const undeployedKey = "undeployed"

// latestDeploymentID returns the ID to pass to waitRollout, empty before the
// first deployment.
func latestDeploymentID(ctx context.Context, c *client.Client, projectID, serviceID string) (string, error) {
	d, err := c.LatestDeployment(ctx, projectID, serviceID)
	if err != nil || d == nil {
		return "", err
	}
	return d.ID, nil
}

// waitRollout waits for the change just sent to be live. The service status
// alone is not enough: it stays running while a new version fails to deploy, so
// the deployment newer than the previous one decides.
func waitRollout(ctx context.Context, c *client.Client, projectID, serviceID, previous string) error {
	start := time.Now()
	return c.Poll(ctx, "the deployment to finish", func() (bool, error) {
		s, err := c.GetService(ctx, projectID, serviceID)
		if err != nil {
			return false, err
		}
		d, err := c.LatestDeployment(ctx, projectID, serviceID)
		if err != nil {
			return false, err
		}
		isNew := d != nil && d.ID != previous
		if isNew {
			switch d.Status {
			case "pending", "building", "deploying":
				return false, nil
			case "failed", "rolled_back":
				reason := "no reason given"
				if d.ErrorCode != nil {
					reason = *d.ErrorCode
				}
				return false, fmt.Errorf("deployment %s ended as %s: %s. See the build and service logs in the dashboard, or run `guara build-logs` and `guara logs`", d.ID, d.Status, reason)
			}
		}
		if !s.Settled() {
			return false, nil
		}
		// Deployments start in the background, and some changes need none.
		if !isNew && s.Status != "stopped" && time.Since(start) < 4*c.PollInterval {
			return false, nil
		}
		if s.Status == "failed" {
			return false, fmt.Errorf("the service failed to start (health: %s)", s.HealthStatus)
		}
		return true, nil
	})
}

// waitSettled waits for changes in progress on a service to end, whatever the result.
func waitSettled(ctx context.Context, c *client.Client, projectID, serviceID string) (*client.Service, error) {
	var s *client.Service
	err := c.Poll(ctx, "the service to settle", func() (done bool, err error) {
		s, err = c.GetService(ctx, projectID, serviceID)
		return err == nil && s.Settled(), err
	})
	return s, err
}

// rollout runs a change that redeploys the service and waits for it.
func (r *serviceResource) rollout(ctx context.Context, projectID, serviceID string, change func() error) error {
	if _, err := waitSettled(ctx, r.client, projectID, serviceID); err != nil {
		return err
	}
	previous, err := latestDeploymentID(ctx, r.client, projectID, serviceID)
	if err != nil {
		return err
	}
	if err := change(); err != nil {
		return err
	}
	return waitRollout(ctx, r.client, projectID, serviceID, previous)
}

// refresh fills the model from the API. Attributes that are not configured stay
// null while the platform has its default for them. Environment variables are
// only read when managed, or on import.
func (r *serviceResource) refresh(ctx context.Context, m *serviceModel) (diags diag.Diagnostics, err error) {
	importing := m.Name.IsNull()
	projectID, id := m.ProjectID.ValueString(), m.ID.ValueString()
	s, err := r.client.GetService(ctx, projectID, id)
	if err != nil {
		return diags, err
	}
	if s.BuildMethod == "catalog" {
		return diags, errors.New("this is a catalog service; manage it with guaracloud_catalog_service")
	}
	if isDeleted(s.Status) {
		return diags, &client.Error{StatusCode: 404, Code: "SERVICE_NOT_FOUND", Message: "The service is being deleted."}
	}
	m.set(s)

	sizing, err := r.client.GetSizing(ctx, projectID, id)
	if err != nil {
		return diags, err
	}
	m.setSizing(sizing)

	if importing || !m.EnvironmentVariables.IsNull() {
		vars, err := r.client.ListVariables(ctx, projectID, id)
		if err != nil {
			return diags, err
		}
		if !importing || len(vars) > 0 {
			diags.Append(m.setVariables(ctx, vars)...)
		}
	}
	return diags, nil
}

func (m *serviceModel) set(s *client.Service) {
	m.Name = types.StringValue(s.Name)
	m.ServiceType = types.StringValue(s.ServiceType)
	m.Port = types.Int64Value(s.Port)
	m.HTTPProtocol = types.StringValue(s.HTTPProtocol)
	m.AutoDeploy = types.BoolValue(s.AutoDeploy)
	m.Slug = types.StringValue(s.Slug)
	m.Subdomain = types.StringPointerValue(s.Subdomain)
	m.URL = types.StringValue(s.URL)
	m.PrivateAddress = types.StringValue(fmt.Sprintf("%s:%d", s.Slug, s.Port))
	m.PrivateEndpointID = types.StringNull()
	if e := s.Endpoint("private"); e != nil {
		m.PrivateEndpointID = types.StringValue(e.ID)
	}
	public := s.Endpoint("public")
	m.Public = types.BoolValue(public != nil && public.IsEnabled)

	// The API also reports the image it built for a GitHub service, so the
	// build method decides which block applies.
	if s.BuildMethod == "image" {
		image := imageModel{}
		if m.Image != nil && s.HasRegistryCredentials {
			image.RegistryCredentials = m.Image.RegistryCredentials
		}
		image.Reference = types.StringPointerValue(s.ImageReference)
		m.Image, m.Github = &image, nil
		return
	}
	g := githubModel{}
	importing := m.Github == nil
	if !importing {
		g = *m.Github
	}
	if s.GithubRepoURL != nil && !sameRepo(g.RepoURL.ValueString(), *s.GithubRepoURL) {
		g.RepoURL = types.StringValue(*s.GithubRepoURL)
	}
	g.Branch = types.StringValue(s.GithubBranch)
	g.RootDirectory = types.StringValue(s.GithubRootDirectory)
	g.BuildMethod = types.StringValue(s.BuildMethod)
	if importing || !g.InstallationID.IsNull() {
		g.InstallationID = types.Int64PointerValue(s.GithubInstallationID)
	}
	if importing || !g.RepoID.IsNull() {
		g.RepoID = types.Int64PointerValue(s.GithubRepoID)
	}
	g.DockerfilePath, g.BuildCommand, g.StartCommand = types.StringNull(), emptyToNull(s.BuildCommand), emptyToNull(s.StartCommand)
	if s.BuildMethod == "dockerfile" {
		var configured types.String
		if !importing {
			configured = m.Github.DockerfilePath
		}
		g.DockerfilePath = keepNullDefault(configured, s.DockerfilePath, "Dockerfile")
		g.BuildCommand, g.StartCommand = types.StringNull(), types.StringNull()
	}
	m.Github, m.Image = &g, nil
}

func sameRepo(a, b string) bool {
	normalize := func(s string) string { return strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".git") }
	return strings.EqualFold(normalize(a), normalize(b))
}

func (m *serviceModel) setSizing(s *client.Sizing) {
	m.Size = nil
	if s.Size.Mode == "custom" {
		m.Size = &sizeModel{CPUMillis: types.Int64Value(s.Size.CPUMillis), MemoryMB: types.Int64Value(s.Size.MemoryMB)}
	}
	m.Autoscaling = nil
	if s.Scaling.Mode == "autoscale" {
		m.Replicas = types.Int64Null()
		m.Autoscaling = &autoscalingModel{
			MinReplicas:         types.Int64Value(s.Scaling.MinReplicas),
			MaxReplicas:         types.Int64Value(s.Scaling.MaxReplicas),
			TargetCPUPercent:    types.Int64Value(s.Scaling.TargetCPUPercent),
			TargetMemoryPercent: types.Int64Value(s.Scaling.TargetMemoryPercent),
		}
	} else if !m.Replicas.IsNull() || s.Scaling.Replicas != 1 {
		m.Replicas = types.Int64Value(s.Scaling.Replicas)
	}
}

func (m *serviceModel) setVariables(ctx context.Context, vars []client.Variable) (diags diag.Diagnostics) {
	values, build := map[string]string{}, []string{}
	for _, v := range vars {
		values[v.Key] = v.Value
		if v.AvailableAtBuild {
			build = append(build, v.Key)
		}
	}
	var d diag.Diagnostics
	m.EnvironmentVariables, d = types.MapValueFrom(ctx, types.StringType, values)
	diags.Append(d...)
	if len(build) > 0 || !m.BuildEnvironmentVariables.IsNull() {
		m.BuildEnvironmentVariables, d = types.SetValueFrom(ctx, types.StringType, build)
		diags.Append(d...)
	}
	return diags
}

func (r *serviceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan serviceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	vars, diags := plan.variables(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, diags := plan.Timeouts.Create(ctx, serviceTimeout)
	resp.Diagnostics.Append(diags...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	projectID := plan.ProjectID.ValueString()
	body := client.Fields{
		"name":          plan.Name.ValueString(),
		"service_type":  plan.ServiceType.ValueString(),
		"http_protocol": plan.HTTPProtocol.ValueString(),
		"is_public":     plan.Public.ValueBool(),
	}
	if !plan.Port.IsUnknown() {
		body["port"] = plan.Port.ValueInt64()
	}
	if !plan.AutoDeploy.IsUnknown() {
		body["auto_deploy"] = plan.AutoDeploy.ValueBool()
	}
	if len(vars) > 0 {
		values, build := map[string]string{}, []string{}
		for _, v := range vars {
			values[v.Key] = v.Value
			if v.AvailableAtBuild {
				build = append(build, v.Key)
			}
		}
		body["env_vars"], body["build_env_keys"] = values, build
	}
	if plan.Github != nil {
		body["github_branch"] = plan.Github.Branch.ValueString()
		maps.Copy(body, plan.Github.source())
		maps.Copy(body, plan.Github.buildConfig())
	} else {
		body["build_method"] = "image"
		body["image_reference"] = plan.Image.Reference.ValueString()
		if c := plan.Image.credentials(); c != nil {
			body["registry_credentials"] = c
		}
	}

	s, err := r.client.CreateService(ctx, projectID, body)
	if err != nil {
		resp.Diagnostics.AddError("Could not create the service", err.Error())
		return
	}
	plan.ID = types.StringValue(s.ID)
	unlock := r.client.Lock(s.ID)
	defer unlock()
	// Saved before waiting, so that a failure does not lose track of the service.
	created := plan
	created.set(s)
	resp.Diagnostics.Append(resp.State.Set(ctx, created)...)

	err = waitRollout(ctx, r.client, projectID, s.ID, "")
	if want := plan.sizing(); err == nil && want != (&serviceModel{}).sizing() {
		err = r.rollout(ctx, projectID, s.ID, func() error { return r.client.UpdateSizing(ctx, projectID, s.ID, want) })
	}
	if err != nil {
		resp.Diagnostics.AddError("The service was created but did not deploy", err.Error())
		return
	}
	diags, err = r.refresh(ctx, &plan)
	resp.Diagnostics.Append(diags...)
	if err != nil {
		resp.Diagnostics.AddError("Could not read the service", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *serviceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m serviceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	diags, err := r.refresh(ctx, &m)
	resp.Diagnostics.Append(diags...)
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the service", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *serviceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state serviceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	vars, diags := plan.variables(ctx)
	resp.Diagnostics.Append(diags...)
	pending, diags := req.Private.GetKey(ctx, undeployedKey)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	undeployed := string(pending) == "true"
	timeout, diags := plan.Timeouts.Update(ctx, serviceTimeout)
	resp.Diagnostics.Append(diags...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	unlock := r.client.Lock(plan.ID.ValueString())
	defer unlock()

	updateErr := r.update(ctx, &plan, &state, vars, &undeployed)
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, undeployedKey, strconv.AppendBool(nil, undeployed))...)
	result := plan
	if updateErr != nil {
		// Record what the platform has now, so that the next plan shows what is left.
		resp.Diagnostics.AddError("Could not update the service", updateErr.Error())
		result = state
	}
	// The wait may have used up the timeout.
	readCtx, cancelRead := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancelRead()
	diags, err := r.refresh(readCtx, &result)
	resp.Diagnostics.Append(diags...)
	if err != nil {
		resp.Diagnostics.AddError("Could not read the service", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, result)...)
}

// update sends each change to the operation that handles it. Variables go
// before the code, because a new version may need them. It keeps undeployed up
// to date, so that the caller can record it after an error.
func (r *serviceResource) update(ctx context.Context, plan, state *serviceModel, vars []client.Variable, undeployed *bool) error {
	projectID, id := plan.ProjectID.ValueString(), plan.ID.ValueString()
	patch := func(setting string, body client.Fields) func() error {
		return func() error { return r.client.UpdateService(ctx, projectID, id, setting, body) }
	}

	deploy := func(change func() error) error {
		before := *undeployed
		s, err := waitSettled(ctx, r.client, projectID, id)
		if err != nil {
			return err
		}
		previous, err := latestDeploymentID(ctx, r.client, projectID, id)
		if err != nil {
			return err
		}
		if err := change(); err != nil {
			return err
		}
		*undeployed = true
		// Only a running service is deployed again by a change of settings. A
		// failed one is deployed at the end, with every change.
		if s.Status == "failed" {
			return nil
		}
		if err := waitRollout(ctx, r.client, projectID, id, previous); err != nil {
			return err
		}
		*undeployed = before
		return nil
	}

	general := client.Fields{}
	if !plan.Name.Equal(state.Name) {
		general["name"] = plan.Name.ValueString()
	}
	if !plan.ServiceType.Equal(state.ServiceType) {
		general["service_type"] = plan.ServiceType.ValueString()
	}
	if !plan.AutoDeploy.IsUnknown() && !plan.AutoDeploy.Equal(state.AutoDeploy) {
		general["auto_deploy"] = plan.AutoDeploy.ValueBool()
	}
	source, newBuild := client.Fields{}, false
	if plan.Github != nil && state.Github != nil {
		before := state.Github.source()
		for k, v := range plan.Github.source() {
			if before[k] != v {
				source[k] = v
			}
		}
		newBuild = !maps.Equal(plan.Github.buildConfig(), state.Github.buildConfig())
	}
	newCredentials := false
	if plan.Image != nil && state.Image != nil {
		after, before := plan.Image.RegistryCredentials, state.Image.RegistryCredentials
		newCredentials = (after == nil) != (before == nil) || (after != nil && *after != *before)
		if newCredentials {
			general["registry_credentials"] = plan.Image.credentials()
		}
	}

	// Off before the change to a worker, which cannot have a public endpoint.
	if state.Public.ValueBool() && !plan.Public.ValueBool() {
		if err := r.setPublic(ctx, projectID, id, false); err != nil {
			return err
		}
	}
	// A worker only takes http1, so this also goes before the type.
	if !plan.HTTPProtocol.Equal(state.HTTPProtocol) && plan.ServiceType.ValueString() == "worker" {
		if err := patch("http-protocol", client.Fields{"http_protocol": plan.HTTPProtocol.ValueString()})(); err != nil {
			return err
		}
	}
	if len(general) > 0 {
		if err := patch("", general)(); err != nil {
			return err
		}
		if newCredentials {
			state.Image.RegistryCredentials = plan.Image.RegistryCredentials
		}
	}
	if !plan.HTTPProtocol.Equal(state.HTTPProtocol) && plan.ServiceType.ValueString() != "worker" {
		if err := patch("http-protocol", client.Fields{"http_protocol": plan.HTTPProtocol.ValueString()})(); err != nil {
			return err
		}
	}
	// Null hands the variables over to the user, as they are.
	if !plan.EnvironmentVariables.IsNull() && (!plan.EnvironmentVariables.Equal(state.EnvironmentVariables) || !plan.BuildEnvironmentVariables.Equal(state.BuildEnvironmentVariables)) {
		err := deploy(func() error { return r.client.ReplaceVariables(ctx, projectID, id, vars) })
		if err != nil {
			return err
		}
	}
	if !plan.Port.IsUnknown() && !plan.Port.Equal(state.Port) {
		if err := deploy(patch("port", client.Fields{"port": plan.Port.ValueInt64()})); err != nil {
			return err
		}
	}
	if want := plan.sizing(); want != state.sizing() {
		err := deploy(func() error { return r.client.UpdateSizing(ctx, projectID, id, want) })
		if err != nil {
			return err
		}
	}
	if len(source) > 0 {
		if _, err := waitSettled(ctx, r.client, projectID, id); err != nil {
			return err
		}
		if err := patch("", source)(); err != nil {
			return err
		}
		*undeployed = true
	}
	var release func() error
	switch {
	case newBuild: // Also builds the new source.
		release = patch("build-method", plan.Github.buildConfig())
	case plan.Image != nil && !plan.Image.Reference.Equal(state.Image.Reference):
		release = patch("image", client.Fields{"image_reference": plan.Image.Reference.ValueString()})
	case *undeployed:
		s, err := waitSettled(ctx, r.client, projectID, id)
		if err != nil {
			return err
		}
		if s.Status != "stopped" { // A stopped service stays stopped, and is deployed by a later apply.
			release = func() error { return r.client.CreateDeployment(ctx, projectID, id) }
		}
	}
	if release != nil {
		err := r.rollout(ctx, projectID, id, func() error {
			err := release()
			*undeployed = *undeployed || err == nil
			return err
		})
		if err != nil {
			return err
		}
		*undeployed = false
	}
	if plan.Public.ValueBool() && !state.Public.ValueBool() {
		return r.setPublic(ctx, projectID, id, true)
	}
	return nil
}

func (r *serviceResource) setPublic(ctx context.Context, projectID, id string, enabled bool) error {
	s, err := r.client.GetService(ctx, projectID, id)
	if err != nil {
		return err
	}
	e := s.Endpoint("public")
	if e == nil {
		if !enabled {
			return nil
		}
		return errors.New("the service has no public endpoint")
	}
	return r.client.UpdateEndpoint(ctx, projectID, id, e.ID, enabled)
}

func (r *serviceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m serviceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, diags := m.Timeouts.Delete(ctx, serviceTimeout)
	resp.Diagnostics.Append(diags...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	projectID, id := m.ProjectID.ValueString(), m.ID.ValueString()
	unlock := r.client.Lock(id)
	defer unlock()
	err := r.detachVolumes(ctx, projectID, id)
	if err == nil {
		err = r.client.DeleteService(ctx, projectID, id)
	}
	if err == nil {
		err = waitServiceGone(ctx, r.client, projectID, id)
	}
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Could not delete the service", err.Error())
	}
}

// detachVolumes keeps the data of the volumes that are still attached. That
// happens when Terraform replaces the service, because it only updates the
// attachment after deleting the old service.
func (r *serviceResource) detachVolumes(ctx context.Context, projectID, serviceID string) error {
	volumes, err := r.client.ListVolumes(ctx, projectID)
	if err != nil {
		return err
	}
	for _, v := range volumes {
		if v.Policy != "portable" || v.Attachment == nil || v.Attachment.ServiceID != serviceID {
			continue
		}
		if err := detachVolume(ctx, r.client, projectID, v.ID, serviceID); err != nil {
			return fmt.Errorf("could not detach volume %s first: %w", v.Name, err)
		}
	}
	return nil
}

func waitServiceGone(ctx context.Context, c *client.Client, projectID, id string) error {
	return waitGone(ctx, c, "the service", func() (string, error) {
		s, err := c.GetService(ctx, projectID, id)
		if err != nil {
			return "", err
		}
		return s.Status, nil
	})
}

func (r *serviceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importIDs(ctx, req, resp, "project_id", "id")
}
