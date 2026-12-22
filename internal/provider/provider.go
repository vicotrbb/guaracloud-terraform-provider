// SPDX-License-Identifier: MPL-2.0

// Package provider implements the Guara Cloud Terraform provider.
package provider

import (
	"context"
	"os"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vicotrbb/terraform-provider-guaracloud/internal/client"
)

const (
	envAPIKey = "GUARA_API_KEY"
	envAPIURL = "GUARA_API_URL"
)

type guaraProvider struct {
	version      string
	pollInterval time.Duration // Zero keeps the default of the client. Set by tests.
}

type providerModel struct {
	APIKey types.String `tfsdk:"api_key"`
	APIURL types.String `tfsdk:"api_url"`
}

// New returns the provider factory.
func New(version string) func() provider.Provider {
	return func() provider.Provider { return &guaraProvider{version: version} }
}

func (p *guaraProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "guaracloud"
	resp.Version = p.version
}

func (p *guaraProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage [Guara Cloud](https://guaracloud.com) projects, services, databases, domains, volumes and cron workers.",
		Attributes: map[string]schema.Attribute{
			"api_key": schema.StringAttribute{
				MarkdownDescription: "API key, created under **API Keys** in the [dashboard](https://app.guaracloud.com). Managing resources needs a key with the `write` scope. Prefer the `GUARA_API_KEY` environment variable, which keeps the key out of your configuration.",
				Optional:            true,
				Sensitive:           true,
			},
			"api_url": schema.StringAttribute{
				MarkdownDescription: "Base URL of the API. Can also be set with the `GUARA_API_URL` environment variable. Defaults to `" + client.DefaultBaseURL + "`.",
				Optional:            true,
			},
		},
	}
}

func (p *guaraProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for name, v := range map[string]types.String{"api_key": cfg.APIKey, "api_url": cfg.APIURL} {
		if v.IsUnknown() {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Unknown provider setting",
				"The value of "+name+" is only known after apply. Set it to a value known during plan, or use an environment variable.")
		}
	}
	apiKey, apiURL := cfg.APIKey.ValueString(), cfg.APIURL.ValueString()
	if apiKey == "" {
		apiKey = os.Getenv(envAPIKey)
	}
	if apiURL == "" {
		apiURL = os.Getenv(envAPIURL)
	}
	if apiURL == "" {
		apiURL = client.DefaultBaseURL
	}
	if apiKey == "" && !cfg.APIKey.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("api_key"), "Missing Guara Cloud API key",
			"Set the "+envAPIKey+" environment variable or the api_key attribute of the provider. Create a key under API Keys at https://app.guaracloud.com.")
	}
	if resp.Diagnostics.HasError() {
		return
	}
	c, err := client.New(apiURL, apiKey, p.version)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("api_url"), "Invalid Guara Cloud API URL", err.Error())
		return
	}
	if p.pollInterval > 0 {
		c.PollInterval = p.pollInterval
	}
	resp.ResourceData = c
	resp.DataSourceData = c
}

func (p *guaraProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		func() resource.Resource { return &projectResource{} },
		func() resource.Resource { return &serviceResource{} },
		func() resource.Resource { return &catalogServiceResource{} },
		func() resource.Resource { return &databaseSettingsResource{} },
		func() resource.Resource { return &databasePublicAccessResource{} },
		func() resource.Resource { return &customDomainResource{} },
		func() resource.Resource { return &dnsZoneResource{} },
		func() resource.Resource { return &dnsRecordResource{} },
		func() resource.Resource { return &volumeResource{} },
		func() resource.Resource { return &volumeAttachmentResource{} },
		func() resource.Resource { return &cronWorkerResource{} },
	}
}

func (p *guaraProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		func() datasource.DataSource { return &accountDataSource{} },
		func() datasource.DataSource { return &projectDataSource{} },
		func() datasource.DataSource { return &serviceDataSource{} },
		func() datasource.DataSource { return &catalogItemDataSource{} },
		func() datasource.DataSource { return &catalogServiceCredentialsDataSource{} },
		func() datasource.DataSource { return &dnsZoneDataSource{} },
		func() datasource.DataSource { return &githubRepositoryDataSource{} },
	}
}
