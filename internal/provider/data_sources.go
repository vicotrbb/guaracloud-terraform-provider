// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vicotrbb/terraform-provider-guaracloud/internal/client"
)

func required(description string) schema.StringAttribute {
	return schema.StringAttribute{MarkdownDescription: description, Required: true}
}

func computed(description string) schema.StringAttribute {
	return schema.StringAttribute{MarkdownDescription: description, Computed: true}
}

func lookup(description string) schema.StringAttribute {
	return schema.StringAttribute{MarkdownDescription: description, Optional: true, Computed: true}
}

func computedInt(description string) schema.Int64Attribute {
	return schema.Int64Attribute{MarkdownDescription: description, Computed: true}
}

func oneOf(attrs ...string) []datasource.ConfigValidator {
	var p []path.Expression
	for _, a := range attrs {
		p = append(p, path.MatchRoot(a))
	}
	return []datasource.ConfigValidator{datasourcevalidator.ExactlyOneOf(p...)}
}

// readDataSource decodes the configuration, runs load and saves the model.
func readDataSource[M any](ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse, what string, load func(*M) (diag.Diagnostics, error)) {
	var m M
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	diags, err := load(&m)
	resp.Diagnostics.Append(diags...)
	if err != nil {
		resp.Diagnostics.AddError("Could not read the "+what, err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

// Account.

type accountDataSource struct{ dataSourceBase }

type accountModel struct {
	ID     types.String `tfsdk:"id"`
	Email  types.String `tfsdk:"email"`
	Name   types.String `tfsdk:"name"`
	Tier   types.String `tfsdk:"tier"`
	Scopes types.List   `tfsdk:"api_key_scopes"`
}

func (d *accountDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_account"
}

func (d *accountDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The account behind the API key. Accounts, plans, team members and API keys are only managed in the [dashboard](https://app.guaracloud.com).",
		Attributes: map[string]schema.Attribute{
			"id":             computed("User ID."),
			"email":          computed("Email address."),
			"name":           computed("Display name."),
			"tier":           computed("Key of the current plan."),
			"api_key_scopes": schema.ListAttribute{MarkdownDescription: "Scopes of the API key: `read` or `write`.", ElementType: types.StringType, Computed: true},
		},
	}
}

func (d *accountDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	readDataSource(ctx, req, resp, "account", func(m *accountModel) (diags diag.Diagnostics, err error) {
		a, err := d.client.GetAccount(ctx)
		if err != nil {
			return nil, err
		}
		m.ID, m.Email, m.Name, m.Tier = types.StringValue(a.ID), types.StringValue(a.Email), types.StringPointerValue(a.Name), types.StringValue(a.Tier)
		m.Scopes, diags = types.ListValueFrom(ctx, types.StringType, a.Scopes)
		return diags, nil
	})
}

// Project.

type projectDataSource struct{ dataSourceBase }

func (d *projectDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (d *projectDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An existing project, found by ID or slug.",
		Attributes: map[string]schema.Attribute{
			"id":            lookup("Project ID. Exactly one of `id` and `slug` must be set."),
			"slug":          lookup("Project slug, as shown in the dashboard. Exactly one of `id` and `slug` must be set."),
			"name":          computed("Project name."),
			"description":   computed("Description."),
			"deploy_region": computed("Region where the project runs."),
			"created_at":    computed("When the project was created."),
		},
	}
}

func (d *projectDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return oneOf("id", "slug")
}

func (d *projectDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	readDataSource(ctx, req, resp, "project", func(m *projectModel) (diag.Diagnostics, error) {
		if !m.ID.IsNull() {
			p, err := d.client.GetProject(ctx, m.ID.ValueString())
			if err == nil {
				m.set(p)
			}
			return nil, err
		}
		all, err := d.client.ListProjects(ctx)
		if err != nil {
			return nil, err
		}
		var found *client.Project
		for i := range all {
			if all[i].Slug != m.Slug.ValueString() || isDeleted(all[i].Status) {
				continue
			}
			// Slugs are unique per account, but the list includes projects shared by others.
			if found != nil {
				return nil, fmt.Errorf("more than one project has the slug %q; use its id", m.Slug.ValueString())
			}
			found = &all[i]
		}
		if found == nil {
			return nil, fmt.Errorf("no project has the slug %q", m.Slug.ValueString())
		}
		m.set(found)
		return nil, nil
	})
}

// Service.

type serviceDataSource struct{ dataSourceBase }

type serviceDataModel struct {
	ID                types.String `tfsdk:"id"`
	ProjectID         types.String `tfsdk:"project_id"`
	Name              types.String `tfsdk:"name"`
	Slug              types.String `tfsdk:"slug"`
	BuildMethod       types.String `tfsdk:"build_method"`
	ServiceType       types.String `tfsdk:"service_type"`
	Status            types.String `tfsdk:"status"`
	Port              types.Int64  `tfsdk:"port"`
	Subdomain         types.String `tfsdk:"subdomain"`
	URL               types.String `tfsdk:"url"`
	PrivateAddress    types.String `tfsdk:"private_address"`
	PrivateEndpointID types.String `tfsdk:"private_endpoint_id"`
}

func (d *serviceDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service"
}

func (d *serviceDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An existing application or catalog service, found by ID or name.",
		Attributes: map[string]schema.Attribute{
			"id":                  lookup("Service ID. Exactly one of `id` and `name` must be set."),
			"name":                lookup("Service name. Exactly one of `id` and `name` must be set."),
			"project_id":          required("ID of the project."),
			"slug":                computed("Host name inside the project."),
			"build_method":        computed("`buildpack`, `dockerfile`, `image`, or `catalog` for catalog services."),
			"service_type":        computed("`web` or `worker`."),
			"status":              computed("Lifecycle status, such as `running`, `stopped` or `failed`."),
			"port":                computedInt("Port the service listens on."),
			"subdomain":           computed("Default `guaracloud.com` host name."),
			"url":                 computed("Public URL while the public endpoint is on; otherwise the private address."),
			"private_address":     computed("Address other services of the project use, as `<slug>:<port>`."),
			"private_endpoint_id": computed("ID of the private endpoint."),
		},
	}
}

func (d *serviceDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return oneOf("id", "name")
}

func (d *serviceDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	readDataSource(ctx, req, resp, "service", func(m *serviceDataModel) (diag.Diagnostics, error) {
		var s *client.Service
		if !m.ID.IsNull() {
			var err error
			if s, err = d.client.GetService(ctx, m.ProjectID.ValueString(), m.ID.ValueString()); err != nil {
				return nil, err
			}
		} else {
			all, err := d.client.ListServices(ctx, m.ProjectID.ValueString())
			if err != nil {
				return nil, err
			}
			for i := range all {
				if all[i].Name == m.Name.ValueString() && !isDeleted(all[i].Status) {
					s = &all[i]
				}
			}
			if s == nil {
				return nil, fmt.Errorf("the project has no service named %q", m.Name.ValueString())
			}
		}
		m.ID, m.Name, m.Slug = types.StringValue(s.ID), types.StringValue(s.Name), types.StringValue(s.Slug)
		m.BuildMethod, m.ServiceType, m.Status = types.StringValue(s.BuildMethod), types.StringValue(s.ServiceType), types.StringValue(s.Status)
		m.Port = types.Int64Value(s.Port)
		m.Subdomain, m.URL = types.StringPointerValue(s.Subdomain), types.StringValue(s.URL)
		m.PrivateAddress = types.StringValue(fmt.Sprintf("%s:%d", s.Slug, s.Port))
		if e := s.Endpoint("private"); e != nil {
			m.PrivateEndpointID = types.StringValue(e.ID)
		}
		return nil, nil
	})
}

// Catalog item.

type catalogItemDataSource struct{ dataSourceBase }

type catalogItemModel struct {
	Slug                 types.String `tfsdk:"slug"`
	Name                 types.String `tfsdk:"name"`
	Category             types.String `tfsdk:"category"`
	Versions             types.List   `tfsdk:"versions"`
	DefaultVersion       types.String `tfsdk:"default_version"`
	DefaultStorageSizeGi types.Int64  `tfsdk:"default_storage_size_gi"`
	MaxStorageSizeGi     types.Int64  `tfsdk:"max_storage_size_gi"`
	UserConfigTypes      types.Map    `tfsdk:"user_config_types"`
	Ports                types.Map    `tfsdk:"ports"`
	LicenseTermsVersion  types.String `tfsdk:"license_terms_version"`
}

func (d *catalogItemDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_catalog_item"
}

func (d *catalogItemDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "What the service catalog offers for an item: versions, settings and storage limits.",
		Attributes: map[string]schema.Attribute{
			"slug":                    required("Slug of the item, such as `postgres`."),
			"name":                    computed("Display name."),
			"category":                computed("Category, such as `database` or `cache`."),
			"versions":                schema.ListAttribute{MarkdownDescription: "Version tags you can deploy.", ElementType: types.StringType, Computed: true},
			"default_version":         computed("Version used when none is given."),
			"default_storage_size_gi": computedInt("Default storage in GiB; null for items without storage."),
			"max_storage_size_gi":     computedInt("Largest storage in GiB. Your plan may allow less."),
			"user_config_types":       schema.MapAttribute{MarkdownDescription: "Settings accepted in `user_config`, with the type of each.", ElementType: types.StringType, Computed: true},
			"ports":                   schema.MapAttribute{MarkdownDescription: "Ports inside the project, by name.", ElementType: types.Int64Type, Computed: true},
			"license_terms_version":   computed("Version of the license terms to accept with `license_terms_version`; null when there are none."),
		},
	}
}

func gibibytes(v *float64) types.Int64 {
	if v == nil {
		return types.Int64Null()
	}
	return types.Int64Value(int64(*v))
}

func (d *catalogItemDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	readDataSource(ctx, req, resp, "catalog item", func(m *catalogItemModel) (diags diag.Diagnostics, err error) {
		item, err := d.client.GetCatalogItem(ctx, m.Slug.ValueString())
		if err != nil {
			return nil, err
		}
		versions, settings, ports := []string{}, map[string]string{}, map[string]int64{}
		for _, v := range item.Versions {
			versions = append(versions, v.Tag)
			if v.Default {
				m.DefaultVersion = types.StringValue(v.Tag)
			}
		}
		for _, c := range item.UserConfig {
			settings[c.Key] = c.Type
		}
		for _, p := range item.Ports {
			ports[p.Name] = p.Port
		}
		m.Name, m.Category = types.StringValue(item.Name), types.StringValue(item.Category)
		m.DefaultStorageSizeGi, m.MaxStorageSizeGi = gibibytes(item.DefaultStorageSizeGi), gibibytes(item.MaxStorageSizeGi)
		if item.LicenseTerms != nil {
			m.LicenseTermsVersion = types.StringValue(item.LicenseTerms.TermsVersion)
		}
		var more diag.Diagnostics
		m.Versions, diags = types.ListValueFrom(ctx, types.StringType, versions)
		m.UserConfigTypes, more = types.MapValueFrom(ctx, types.StringType, settings)
		diags.Append(more...)
		m.Ports, more = types.MapValueFrom(ctx, types.Int64Type, ports)
		diags.Append(more...)
		return diags, nil
	})
}

// Catalog service credentials.

type catalogServiceCredentialsDataSource struct{ dataSourceBase }

type catalogServiceCredentialsModel struct {
	ProjectID        types.String `tfsdk:"project_id"`
	ServiceID        types.String `tfsdk:"service_id"`
	ConnectionString types.String `tfsdk:"connection_string"`
	Fields           types.Map    `tfsdk:"fields"`
}

func (d *catalogServiceCredentialsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_catalog_service_credentials"
}

func (d *catalogServiceCredentialsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Connection details of a catalog service, such as a database.\n\n" +
			"~> The credentials are stored in the Terraform state. Keep the state in an encrypted backend with restricted access.",
		Attributes: map[string]schema.Attribute{
			"project_id": required("ID of the project."),
			"service_id": required("ID of the catalog service."),
			"connection_string": schema.StringAttribute{
				MarkdownDescription: "Ready-to-use connection string with the private address, which only services of the same project reach. Empty for services without one.",
				Computed:            true,
				Sensitive:           true,
			},
			"fields": schema.MapAttribute{
				MarkdownDescription: "Connection details by name, such as `username`, `password` and `database`. The names depend on the type of service.",
				ElementType:         types.StringType,
				Computed:            true,
				Sensitive:           true,
			},
		},
	}
}

func (d *catalogServiceCredentialsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	readDataSource(ctx, req, resp, "credentials", func(m *catalogServiceCredentialsModel) (diags diag.Diagnostics, err error) {
		c, err := d.client.GetCredentials(ctx, m.ProjectID.ValueString(), m.ServiceID.ValueString())
		if err != nil {
			return nil, err
		}
		m.ConnectionString = types.StringValue(c.ConnectionString)
		m.Fields, diags = types.MapValueFrom(ctx, types.StringType, c.Fields)
		return diags, nil
	})
}

// DNS zone.

type dnsZoneDataSource struct{ dataSourceBase }

func (d *dnsZoneDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dns_zone"
}

func (d *dnsZoneDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An existing Guara DNS zone, found by its domain.",
		Attributes: map[string]schema.Attribute{
			"name":        required("The domain, such as `example.com.br`."),
			"id":          computed("Zone ID."),
			"project_id":  computed("ID of the project the zone belongs to."),
			"status":      computed("`pending` or `active`."),
			"nameservers": schema.ListAttribute{MarkdownDescription: "Nameservers to set at the registrar.", ElementType: types.StringType, Computed: true},
		},
	}
}

func (d *dnsZoneDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	readDataSource(ctx, req, resp, "DNS zone", func(m *dnsZoneModel) (diag.Diagnostics, error) {
		name := m.Name.ValueString()
		z, err := d.client.FindDNSZone(ctx, func(z *client.DNSZone) bool {
			return z.Name == name || (z.UnicodeName != nil && *z.UnicodeName == name)
		})
		if err != nil {
			return nil, err
		}
		return m.set(ctx, z), nil
	})
}

// GitHub repository.

type githubRepositoryDataSource struct{ dataSourceBase }

type githubRepositoryModel struct {
	FullName       types.String `tfsdk:"full_name"`
	ID             types.Int64  `tfsdk:"id"`
	InstallationID types.Int64  `tfsdk:"installation_id"`
	URL            types.String `tfsdk:"url"`
	DefaultBranch  types.String `tfsdk:"default_branch"`
	Private        types.Bool   `tfsdk:"private"`
}

func (d *githubRepositoryDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_github_repository"
}

func (d *githubRepositoryDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A GitHub repository your account can deploy from. Connect GitHub accounts and organizations in the [dashboard](https://app.guaracloud.com).",
		Attributes: map[string]schema.Attribute{
			"full_name": schema.StringAttribute{
				MarkdownDescription: "Repository as `owner/name`.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^[^/\s]+/[^/\s]+$`), "must be owner/name")},
			},
			"id":              computedInt("GitHub ID of the repository."),
			"installation_id": computedInt("ID of the GitHub App installation that grants access."),
			"url":             computed("URL of the repository."),
			"default_branch":  computed("Default branch."),
			"private":         schema.BoolAttribute{MarkdownDescription: "Whether the repository is private.", Computed: true},
		},
	}
}

func (d *githubRepositoryDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	readDataSource(ctx, req, resp, "GitHub repository", func(m *githubRepositoryModel) (diag.Diagnostics, error) {
		r, err := d.client.FindGithubRepository(ctx, m.FullName.ValueString())
		if err != nil {
			return nil, err
		}
		m.ID, m.InstallationID = types.Int64Value(r.ID), types.Int64Value(r.InstallationID)
		m.URL, m.DefaultBranch, m.Private = types.StringValue(r.HTMLURL), types.StringValue(r.DefaultBranch), types.BoolValue(r.Private)
		return nil, nil
	})
}
