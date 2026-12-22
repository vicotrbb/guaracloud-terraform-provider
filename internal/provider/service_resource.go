// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"regexp"
	"slices"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vicotrbb/terraform-provider-guaracloud/internal/client"
)

const serviceTimeout = 30 * time.Minute

var (
	_ resource.ResourceWithImportState      = &serviceResource{}
	_ resource.ResourceWithConfigValidators = &serviceResource{}
	_ resource.ResourceWithValidateConfig   = &serviceResource{}
	_ resource.ResourceWithModifyPlan       = &serviceResource{}

	variableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	serviceName  = regexp.MustCompile(`^[^/\\<>]+$`)
)

type serviceResource struct{ resourceBase }

type serviceModel struct {
	ID                        types.String      `tfsdk:"id"`
	ProjectID                 types.String      `tfsdk:"project_id"`
	Name                      types.String      `tfsdk:"name"`
	ServiceType               types.String      `tfsdk:"service_type"`
	Github                    *githubModel      `tfsdk:"github"`
	Image                     *imageModel       `tfsdk:"image"`
	Port                      types.Int64       `tfsdk:"port"`
	HTTPProtocol              types.String      `tfsdk:"http_protocol"`
	Public                    types.Bool        `tfsdk:"public"`
	AutoDeploy                types.Bool        `tfsdk:"auto_deploy"`
	EnvironmentVariables      types.Map         `tfsdk:"environment_variables"`
	BuildEnvironmentVariables types.Set         `tfsdk:"build_environment_variables"`
	Size                      *sizeModel        `tfsdk:"size"`
	Replicas                  types.Int64       `tfsdk:"replicas"`
	Autoscaling               *autoscalingModel `tfsdk:"autoscaling"`
	Slug                      types.String      `tfsdk:"slug"`
	Subdomain                 types.String      `tfsdk:"subdomain"`
	URL                       types.String      `tfsdk:"url"`
	PrivateAddress            types.String      `tfsdk:"private_address"`
	PrivateEndpointID         types.String      `tfsdk:"private_endpoint_id"`
	Timeouts                  timeouts.Value    `tfsdk:"timeouts"`
}

type githubModel struct {
	RepoURL        types.String `tfsdk:"repo_url"`
	Branch         types.String `tfsdk:"branch"`
	InstallationID types.Int64  `tfsdk:"installation_id"`
	RepoID         types.Int64  `tfsdk:"repo_id"`
	RootDirectory  types.String `tfsdk:"root_directory"`
	BuildMethod    types.String `tfsdk:"build_method"`
	DockerfilePath types.String `tfsdk:"dockerfile_path"`
	BuildCommand   types.String `tfsdk:"build_command"`
	StartCommand   types.String `tfsdk:"start_command"`
}

type imageModel struct {
	Reference           types.String              `tfsdk:"reference"`
	RegistryCredentials *registryCredentialsModel `tfsdk:"registry_credentials"`
}

type registryCredentialsModel struct {
	RegistryURL types.String `tfsdk:"registry_url"`
	Username    types.String `tfsdk:"username"`
	Password    types.String `tfsdk:"password"`
}

type sizeModel struct {
	CPUMillis types.Int64 `tfsdk:"cpu_millis"`
	MemoryMB  types.Int64 `tfsdk:"memory_mb"`
}

type autoscalingModel struct {
	MinReplicas         types.Int64 `tfsdk:"min_replicas"`
	MaxReplicas         types.Int64 `tfsdk:"max_replicas"`
	TargetCPUPercent    types.Int64 `tfsdk:"target_cpu_percent"`
	TargetMemoryPercent types.Int64 `tfsdk:"target_memory_percent"`
}

func (r *serviceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service"
}

func (r *serviceResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	command := func(what string) schema.StringAttribute {
		return schema.StringAttribute{
			MarkdownDescription: what + " command for the `buildpack` method, without shell operators such as `;`, `|`, `&` or `$`. Detected automatically when omitted.",
			Optional:            true,
			Validators:          []validator.String{stringvalidator.LengthBetween(1, 500)},
		}
	}
	percent := func(what string) schema.Int64Attribute {
		return schema.Int64Attribute{
			MarkdownDescription: "Average " + what + " use, in percent, that the autoscaler aims for, from 50 to 99. Defaults to `70`.",
			Optional:            true,
			Computed:            true,
			Default:             int64default.StaticInt64(70),
			Validators:          []validator.Int64{int64validator.Between(50, 99)},
		}
	}
	replicas := func(description string) schema.Int64Attribute {
		return schema.Int64Attribute{
			MarkdownDescription: description,
			Required:            true,
			Validators:          []validator.Int64{int64validator.Between(1, 10)},
		}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "An application service, built from a GitHub repository or deployed from a registry image.\n\n" +
			"Creating a service, or changing its source, port, variables or size, waits for the rollout and fails if the deployment fails. If the **first** deployment fails, Terraform marks the service as tainted and the next apply creates it again.\n\n" +
			"For databases, caches and queues use `guaracloud_catalog_service`. For persistent storage use `guaracloud_volume`.",
		Attributes: map[string]schema.Attribute{
			"id":         idAttribute("Service ID."),
			"project_id": parentIDAttribute("ID of the project."),
			"name": schema.StringAttribute{
				MarkdownDescription: "Service name, 3 to 40 characters, unique in the project. Renaming keeps the URL and the private address.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(3, 40),
					stringvalidator.RegexMatches(serviceName, `must not contain /, \, < or >`),
				},
			},
			"service_type": schema.StringAttribute{
				MarkdownDescription: "`web` receives traffic on its port; `worker` runs in the background and accepts no connections. Defaults to `web`.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("web"),
				Validators:          []validator.String{stringvalidator.OneOf("web", "worker")},
			},
			"github": schema.SingleNestedAttribute{
				MarkdownDescription: "Builds the service from a GitHub repository. Exactly one of `github` and `image` must be set; switching between them creates a new service.",
				Optional:            true,
				PlanModifiers:       []planmodifier.Object{replaceIfAddedOrRemoved()},
				Attributes: map[string]schema.Attribute{
					"repo_url": schema.StringAttribute{
						MarkdownDescription: "URL of the repository, such as `https://github.com/acme/store`.",
						Required:            true,
						Validators:          []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^https://`), "must be an https:// URL")},
					},
					"branch": schema.StringAttribute{
						MarkdownDescription: "Branch to deploy. Defaults to `main`. The API cannot change the branch of an existing service: change it in the dashboard first, and then here.",
						Optional:            true,
						Computed:            true,
						Default:             stringdefault.StaticString("main"),
					},
					"installation_id": schema.Int64Attribute{
						MarkdownDescription: "ID of the GitHub App installation that grants access to the repository. Needed for private repositories; see the `guaracloud_github_repository` data source.",
						Optional:            true,
					},
					"repo_id": schema.Int64Attribute{
						MarkdownDescription: "GitHub ID of the repository; see the `guaracloud_github_repository` data source.",
						Optional:            true,
					},
					"root_directory": schema.StringAttribute{
						MarkdownDescription: "Directory of the repository the build runs from, for monorepos. Defaults to `/`.",
						Optional:            true,
						Computed:            true,
						Default:             stringdefault.StaticString("/"),
					},
					"build_method": schema.StringAttribute{
						MarkdownDescription: "`buildpack` (detected from the code) or `dockerfile`. Defaults to `buildpack`.",
						Optional:            true,
						Computed:            true,
						Default:             stringdefault.StaticString("buildpack"),
						Validators:          []validator.String{stringvalidator.OneOf("buildpack", "dockerfile")},
					},
					"dockerfile_path": schema.StringAttribute{
						MarkdownDescription: "Dockerfile path relative to the root directory, for the `dockerfile` method. The platform uses `Dockerfile` when omitted.",
						Optional:            true,
						Validators:          []validator.String{stringvalidator.LengthBetween(1, 500)},
					},
					"build_command": command("Build"),
					"start_command": command("Start"),
				},
			},
			"image": schema.SingleNestedAttribute{
				MarkdownDescription: "Deploys the service from a registry image. Exactly one of `github` and `image` must be set; switching between them creates a new service.",
				Optional:            true,
				PlanModifiers:       []planmodifier.Object{replaceIfAddedOrRemoved()},
				Attributes: map[string]schema.Attribute{
					"reference": schema.StringAttribute{
						MarkdownDescription: "Full image reference, such as `ghcr.io/acme/store:39`. Use a new tag for each release: a tag that is already deployed is not pulled again. If your CI deploys new tags, add `lifecycle { ignore_changes = [image.reference] }`.",
						Required:            true,
						Validators:          []validator.String{stringvalidator.LengthBetween(1, 500)},
					},
					"registry_credentials": schema.SingleNestedAttribute{
						MarkdownDescription: "Credentials of a private registry, tested against the registry before they are saved.",
						Optional:            true,
						Attributes: map[string]schema.Attribute{
							"registry_url": schema.StringAttribute{
								MarkdownDescription: "URL of the registry, such as `https://ghcr.io`.",
								Required:            true,
							},
							"username": schema.StringAttribute{
								MarkdownDescription: "User name.",
								Required:            true,
								Validators:          []validator.String{stringvalidator.LengthBetween(1, 256)},
							},
							"password": schema.StringAttribute{
								MarkdownDescription: "Password or token. Stored in the Terraform state; the API never returns it.",
								Required:            true,
								Sensitive:           true,
								Validators:          []validator.String{stringvalidator.LengthBetween(1, 4096)},
							},
						},
					},
				},
			},
			"port": schema.Int64Attribute{
				MarkdownDescription: "Port the application listens on. The platform also sets it in the `PORT` variable, and uses `3000` when omitted.",
				Optional:            true,
				Computed:            true,
				Validators:          []validator.Int64{int64validator.Between(1, 65535)},
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"http_protocol": schema.StringAttribute{
				MarkdownDescription: "What the application accepts on its port: `http1`, `http2` (without TLS) or `grpc`. Defaults to `http1`.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("http1"),
				Validators:          []validator.String{stringvalidator.OneOf("http1", "http2", "grpc")},
			},
			"public": schema.BoolAttribute{
				MarkdownDescription: "Whether the service answers at its public `guaracloud.com` URL and custom domains. When false, only services of the project reach it. Defaults to `false`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
			"auto_deploy": schema.BoolAttribute{
				MarkdownDescription: "Whether a push to the branch deploys the service. The platform turns it on when omitted.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"environment_variables": schema.MapAttribute{
				MarkdownDescription: "Every environment variable of the service: variables that are not in the map are removed. Leave it out to manage variables outside Terraform; removing it later keeps the variables, and an empty map deletes them. Names such as `PATH`, `PORT`, `NODE_ENV` and those starting with `GUARA_` are reserved.",
				ElementType:         types.StringType,
				Optional:            true,
				Sensitive:           true,
				Validators: []validator.Map{
					mapvalidator.NoNullValues(),
					mapvalidator.KeysAre(stringvalidator.LengthAtMost(255), stringvalidator.RegexMatches(variableName, "must start with a letter or _ and contain only letters, digits and _")),
					mapvalidator.ValueStringsAre(stringvalidator.LengthAtMost(10000)),
				},
			},
			"build_environment_variables": schema.SetAttribute{
				MarkdownDescription: "Names from `environment_variables` that are also available while the image is built.",
				ElementType:         types.StringType,
				Optional:            true,
				Validators:          []validator.Set{setvalidator.NoNullValues(), setvalidator.AlsoRequires(path.MatchRoot("environment_variables"))},
			},
			"size": schema.SingleNestedAttribute{
				MarkdownDescription: "CPU and memory of each instance, from the sizes your plan offers. Leave it out for the default size of the plan.",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"cpu_millis": schema.Int64Attribute{
						MarkdownDescription: "CPU in millicores; `1000` is one vCPU.",
						Required:            true,
						Validators:          []validator.Int64{int64validator.AtLeast(1)},
					},
					"memory_mb": schema.Int64Attribute{
						MarkdownDescription: "Memory in MiB.",
						Required:            true,
						Validators:          []validator.Int64{int64validator.AtLeast(1)},
					},
				},
			},
			"replicas": schema.Int64Attribute{
				MarkdownDescription: "Fixed number of instances, from 1 to 10 and within your plan. One when omitted. Conflicts with `autoscaling`.",
				Optional:            true,
				Validators:          []validator.Int64{int64validator.Between(1, 10)},
			},
			"autoscaling": schema.SingleNestedAttribute{
				MarkdownDescription: "Adds and removes instances with the load. Conflicts with `replicas`, and with volumes attached to the service.",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"min_replicas":          replicas("Minimum number of instances."),
					"max_replicas":          replicas("Maximum number of instances."),
					"target_cpu_percent":    percent("CPU"),
					"target_memory_percent": percent("memory"),
				},
			},
			"slug":      idAttribute("Service name plus a short suffix; the host name inside the project."),
			"subdomain": idAttribute("Default `guaracloud.com` host name. It never changes."),
			"url": schema.StringAttribute{
				MarkdownDescription: "Public URL while `public` is on; otherwise the private address.",
				Computed:            true,
			},
			"private_address": schema.StringAttribute{
				MarkdownDescription: "Address other services of the project use, as `<slug>:<port>`.",
				Computed:            true,
			},
			"private_endpoint_id": idAttribute("ID of the private endpoint, which `guaracloud_cron_worker` takes."),
			"timeouts":            timeouts.Attributes(ctx, timeouts.Opts{Create: true, Update: true, Delete: true}),
		},
	}
}

func (r *serviceResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.ExactlyOneOf(path.MatchRoot("github"), path.MatchRoot("image")),
		resourcevalidator.Conflicting(path.MatchRoot("replicas"), path.MatchRoot("autoscaling")),
	}
}

func (r *serviceResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var method, dockerfile, build, start, kind, protocol types.String
	var public types.Bool
	var lowest, highest types.Int64
	github, scaling := path.Root("github"), path.Root("autoscaling")
	for _, a := range []struct {
		path   path.Path
		target any
	}{
		{github.AtName("build_method"), &method},
		{github.AtName("dockerfile_path"), &dockerfile},
		{github.AtName("build_command"), &build},
		{github.AtName("start_command"), &start},
		{path.Root("service_type"), &kind},
		{path.Root("http_protocol"), &protocol},
		{path.Root("public"), &public},
		{scaling.AtName("min_replicas"), &lowest},
		{scaling.AtName("max_replicas"), &highest},
	} {
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, a.path, a.target)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if !method.IsUnknown() && method.ValueString() != "dockerfile" && !dockerfile.IsNull() && !dockerfile.IsUnknown() {
		resp.Diagnostics.AddAttributeError(github.AtName("dockerfile_path"), "Invalid build settings", `dockerfile_path needs build_method = "dockerfile".`)
	}
	set := func(v types.String) bool { return !v.IsNull() && !v.IsUnknown() }
	if method.ValueString() == "dockerfile" && (set(build) || set(start)) {
		resp.Diagnostics.AddAttributeError(github.AtName("build_method"), "Invalid build settings", `build_command and start_command need build_method = "buildpack".`)
	}
	if kind.ValueString() == "worker" && public.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("public"), "Invalid worker settings", "A worker accepts no connections, so it cannot be public.")
	}
	if kind.ValueString() == "worker" && !protocol.IsUnknown() && !protocol.IsNull() && protocol.ValueString() != "http1" {
		resp.Diagnostics.AddAttributeError(path.Root("http_protocol"), "Invalid worker settings", "http2 and grpc are only for web services.")
	}
	if !lowest.IsUnknown() && !highest.IsUnknown() && lowest.ValueInt64() > highest.ValueInt64() {
		resp.Diagnostics.AddAttributeError(scaling.AtName("min_replicas"), "Invalid autoscaling settings", "min_replicas must not be greater than max_replicas.")
	}
}

// ModifyPlan refuses what the API cannot change, and keeps the addresses known
// while nothing they depend on changes.
func (r *serviceResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || changes(ctx, req, &resp.Diagnostics, "project_id") {
		return
	}
	get := func(name string, before, after any) {
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root(name), before)...)
		resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root(name), after)...)
	}
	var portBefore, portAfter types.Int64
	var publicBefore, publicAfter types.Bool
	get("port", &portBefore, &portAfter)
	get("public", &publicBefore, &publicAfter)
	if resp.Diagnostics.HasError() {
		return
	}

	branch := path.Root("github").AtName("branch")
	var branchBefore, branchAfter types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, branch, &branchBefore)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, branch, &branchAfter)...)
	if branchBefore.IsNull() != branchAfter.IsNull() {
		return // Another kind of source replaces the service.
	}
	if !branchAfter.IsUnknown() && !branchAfter.Equal(branchBefore) {
		resp.Diagnostics.AddAttributeError(branch, "The branch cannot be changed through the API",
			"The service deploys "+branchBefore.ValueString()+". Change the deploy branch in the settings of the service in the dashboard, and then run Terraform again. To create the service again instead, run `terraform taint` on this resource first.")
		return
	}

	pending, diags := req.Private.GetKey(ctx, undeployedKey)
	resp.Diagnostics.Append(diags...)
	if string(pending) == "true" {
		resp.Diagnostics.AddWarning("The last change of the service was not deployed", "The service will be deployed again, even if its configuration did not change.")
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("url"), types.StringUnknown())...)
		return
	}

	if !portBefore.Equal(portAfter) {
		return
	}
	keep := []string{"private_address"}
	if publicBefore.Equal(publicAfter) {
		keep = append(keep, "url")
	}
	for _, name := range keep {
		var v types.String
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root(name), &v)...)
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(name), v)...)
	}
}

func (m *serviceModel) sizing() client.Sizing {
	s := client.Sizing{
		Size:    client.Size{Mode: "automatic"},
		Scaling: client.Scaling{Mode: "fixed", Replicas: 1},
	}
	if m.Size != nil {
		s.Size = client.Size{Mode: "custom", CPUMillis: m.Size.CPUMillis.ValueInt64(), MemoryMB: m.Size.MemoryMB.ValueInt64()}
	}
	if !m.Replicas.IsNull() {
		s.Scaling.Replicas = m.Replicas.ValueInt64()
	}
	if a := m.Autoscaling; a != nil {
		s.Scaling = client.Scaling{
			Mode:                "autoscale",
			MinReplicas:         a.MinReplicas.ValueInt64(),
			MaxReplicas:         a.MaxReplicas.ValueInt64(),
			TargetCPUPercent:    a.TargetCPUPercent.ValueInt64(),
			TargetMemoryPercent: a.TargetMemoryPercent.ValueInt64(),
		}
	}
	return s
}

// variables also checks what validation cannot: names and values that were
// unknown until the apply.
func (m *serviceModel) variables(ctx context.Context) ([]client.Variable, diag.Diagnostics) {
	values, build := map[string]string{}, []string{}
	diags := m.EnvironmentVariables.ElementsAs(ctx, &values, false)
	diags.Append(m.BuildEnvironmentVariables.ElementsAs(ctx, &build, false)...)
	for _, k := range build {
		if _, ok := values[k]; !ok && !diags.HasError() {
			diags.AddAttributeError(path.Root("build_environment_variables"), "Unknown variable name", k+" is not in environment_variables.")
		}
	}
	vars := make([]client.Variable, 0, len(values))
	for k, v := range values {
		vars = append(vars, client.Variable{Key: k, Value: v, AvailableAtBuild: slices.Contains(build, k)})
	}
	return vars, diags
}

func (i *imageModel) credentials() any {
	if i.RegistryCredentials == nil {
		return nil
	}
	return client.Fields{
		"registry_url": i.RegistryCredentials.RegistryURL.ValueString(),
		"username":     i.RegistryCredentials.Username.ValueString(),
		"password":     i.RegistryCredentials.Password.ValueString(),
	}
}

// buildConfig is the body of the build method operation.
func (g *githubModel) buildConfig() client.Fields {
	f := client.Fields{"build_method": g.BuildMethod.ValueString()}
	for name, v := range map[string]types.String{"dockerfile_path": g.DockerfilePath, "build_command": g.BuildCommand, "start_command": g.StartCommand} {
		if !v.IsNull() {
			f[name] = v.ValueString()
		}
	}
	return f
}

// source is where the code comes from, without the branch, which can only be
// sent when the service is created.
func (g *githubModel) source() client.Fields {
	f := client.Fields{
		"github_repo_url":       g.RepoURL.ValueString(),
		"github_root_directory": g.RootDirectory.ValueString(),
	}
	if !g.InstallationID.IsNull() {
		f["github_installation_id"] = g.InstallationID.ValueInt64()
	}
	if !g.RepoID.IsNull() {
		f["github_repo_id"] = g.RepoID.ValueInt64()
	}
	return f
}
