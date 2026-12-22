// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Fields is a request body. Only the keys present are sent, and a nil value is
// sent as null, which PATCH operations tell apart from an absent field.
type Fields map[string]any

// Account is the account behind the API key.
type Account struct {
	ID     string   `json:"id"`
	Email  string   `json:"email"`
	Name   *string  `json:"name"`
	Tier   string   `json:"tier"`
	Scopes []string `json:"api_key_scopes"`
}

// Project groups services.
type Project struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Slug         string  `json:"slug"`
	Description  *string `json:"description"`
	Status       string  `json:"status"`
	DeployRegion string  `json:"deploy_region"`
	CreatedAt    string  `json:"created_at"`
}

// Endpoint is an address of a service.
type Endpoint struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	IsEnabled bool   `json:"is_enabled"`
	URL       string `json:"url"`
}

// Service is an application or a catalog service.
type Service struct {
	ID                     string     `json:"id"`
	ProjectID              string     `json:"project_id"`
	Name                   string     `json:"name"`
	Slug                   string     `json:"slug"`
	Subdomain              *string    `json:"subdomain"`
	URL                    string     `json:"url"`
	GithubRepoURL          *string    `json:"github_repo_url"`
	GithubBranch           string     `json:"github_branch"`
	GithubInstallationID   *int64     `json:"github_installation_id"`
	GithubRepoID           *int64     `json:"github_repo_id"`
	GithubRootDirectory    string     `json:"github_root_directory"`
	DockerfilePath         string     `json:"dockerfile_path"`
	BuildCommand           *string    `json:"build_command"`
	StartCommand           *string    `json:"start_command"`
	BuildMethod            string     `json:"build_method"`
	ServiceType            string     `json:"service_type"`
	ImageReference         *string    `json:"image_reference"`
	HasRegistryCredentials bool       `json:"has_registry_credentials"`
	AutoDeploy             bool       `json:"auto_deploy"`
	Port                   int64      `json:"port"`
	Status                 string     `json:"status"`
	HealthStatus           string     `json:"health_status"`
	HTTPProtocol           string     `json:"http_protocol"`
	Endpoints              []Endpoint `json:"endpoints"`
	Storage                struct {
		SizeMi *int64 `json:"size_mi"`
	} `json:"storage"`
	CreatedAt string `json:"created_at"`

	// Only for catalog services. Returned by the API but not in its reference.
	CatalogSlug    *string        `json:"catalog_slug"`
	CatalogVersion *string        `json:"catalog_version"`
	CatalogConfig  map[string]any `json:"catalog_config"`
}

// Endpoint returns the endpoint of a type, or nil.
func (s *Service) Endpoint(kind string) *Endpoint {
	for i := range s.Endpoints {
		if s.Endpoints[i].Type == kind {
			return &s.Endpoints[i]
		}
	}
	return nil
}

// Settled reports whether no change of the service is in progress.
func (s *Service) Settled() bool {
	return s.Status == "running" || s.Status == "stopped" || s.Status == "failed"
}

// Sizing is the size and scaling of a service.
type Sizing struct {
	Size    Size    `json:"size"`
	Scaling Scaling `json:"scaling"`
}

// Size is the size of each instance.
type Size struct {
	Mode      string `json:"mode"`
	CPUMillis int64  `json:"cpu_millis,omitempty"`
	MemoryMB  int64  `json:"memory_mb,omitempty"`
}

// Scaling is a fixed number of instances or autoscaling.
type Scaling struct {
	Mode                string `json:"mode"`
	Replicas            int64  `json:"replicas,omitempty"`
	MinReplicas         int64  `json:"min_replicas,omitempty"`
	MaxReplicas         int64  `json:"max_replicas,omitempty"`
	TargetCPUPercent    int64  `json:"target_cpu_percent,omitempty"`
	TargetMemoryPercent int64  `json:"target_memory_percent,omitempty"`
}

// Variable is an environment variable.
type Variable struct {
	Key              string `json:"key"`
	Value            string `json:"value"`
	AvailableAtBuild bool   `json:"availableAtBuild"`
}

type variables struct {
	Variables []Variable `json:"variables"`
}

// Deployment is one build and rollout of a service.
type Deployment struct {
	ID        string  `json:"id"`
	Status    string  `json:"status"`
	ErrorCode *string `json:"error_code"`
}

// CatalogItem is something the service catalog can deploy.
type CatalogItem struct {
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	Category string `json:"category"`
	Versions []struct {
		Tag     string `json:"tag"`
		Default bool   `json:"default"`
	} `json:"versions"`
	DefaultStorageSizeGi *float64 `json:"defaultStorageSizeGi"`
	MaxStorageSizeGi     *float64 `json:"maxStorageSizeGi"`
	UserConfig           []struct {
		Key  string `json:"key"`
		Type string `json:"type"`
	} `json:"userConfig"`
	LicenseTerms *struct {
		TermsVersion string `json:"termsVersion"`
	} `json:"licenseTerms"`
	Ports []struct {
		Name string `json:"name"`
		Port int64  `json:"port"`
	} `json:"ports"`
}

// Credentials are the connection details of a catalog service.
type Credentials struct {
	Fields           map[string]string `json:"fields"`
	ConnectionString string            `json:"connection_string"`
}

// MaintenanceWindow is a weekly one-hour window.
type MaintenanceWindow struct {
	DayOfWeek int64 `json:"day_of_week"`
	HourUTC   int64 `json:"hour_utc"`
}

// Pooler is the connection pooler of a database.
type Pooler struct {
	PoolMode        *string `json:"pool_mode,omitempty"`
	DefaultPoolSize int64   `json:"default_pool_size"`
	MaxClientConn   int64   `json:"max_client_conn"`
}

// ManagedDatabase holds the settings of a managed database.
type ManagedDatabase struct {
	HA struct {
		Enabled bool `json:"enabled"`
	} `json:"ha"`
	MaintenanceWindow *MaintenanceWindow `json:"maintenance_window"`
	Pooler            *Pooler            `json:"pooler"`
	Privileges        struct {
		CreateRole *bool `json:"create_role"`
		CreateDB   *bool `json:"create_db"`
		BypassRLS  *bool `json:"bypass_rls"`
		CreateUser *bool `json:"create_user"`
		Process    *bool `json:"process"`
	} `json:"privileges"`
	Extensions []struct {
		Name    string `json:"name"`
		Enabled *bool  `json:"enabled"`
		Desired *bool  `json:"desired"`
	} `json:"extensions"`
}

// PublicAccess is the public endpoint of a database.
type PublicAccess struct {
	Protocol     string   `json:"protocol"`
	Enabled      bool     `json:"enabled"`
	Host         *string  `json:"host"`
	Port         int64    `json:"port"`
	AllowedCIDRs []string `json:"allowed_cidrs"`
}

// Domain is a hostname of a service.
type Domain struct {
	ID            string      `json:"id"`
	Domain        string      `json:"domain"`
	UnicodeDomain *string     `json:"unicode_domain"`
	Status        string      `json:"status"`
	CNAMETarget   *string     `json:"cname_target"`
	DNSRecords    []DomainDNS `json:"dns_records"`
	DNSZone       *struct {
		ID string `json:"id"`
	} `json:"dns_zone"`
}

// DomainDNS is a record to create at an external DNS provider.
type DomainDNS struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Value string `json:"value"`
	When  string `json:"when"`
}

// DNSZone is a domain on Guara DNS.
type DNSZone struct {
	ID          string   `json:"id"`
	ProjectID   string   `json:"project_id"`
	Name        string   `json:"name"`
	UnicodeName *string  `json:"unicode_name"`
	Status      string   `json:"status"`
	Nameservers []string `json:"nameservers"`
}

// DNSRecord is a record of a zone.
type DNSRecord struct {
	ID   string     `json:"id,omitempty"`
	Type string     `json:"type"`
	Name string     `json:"name"`
	TTL  *int64     `json:"ttl,omitempty"`
	Data RecordData `json:"data"`
}

// RecordData is the data of a record; the fields used depend on its type.
type RecordData struct {
	Address    *string `json:"address,omitempty"`
	Target     *string `json:"target,omitempty"`
	Exchange   *string `json:"exchange,omitempty"`
	Value      *string `json:"value,omitempty"`
	Nameserver *string `json:"nameserver,omitempty"`
	Priority   *int64  `json:"priority,omitempty"`
	Weight     *int64  `json:"weight,omitempty"`
	Port       *int64  `json:"port,omitempty"`
	Flags      *int64  `json:"flags,omitempty"`
	Tag        *string `json:"tag,omitempty"`
}

// Volume is persistent storage of a project.
type Volume struct {
	ID          string  `json:"id"`
	ProjectID   string  `json:"project_id"`
	Name        string  `json:"name"`
	Slug        string  `json:"slug"`
	Description *string `json:"description"`
	SizeMi      int64   `json:"size_mi"`
	Status      string  `json:"status"`
	Policy      string  `json:"lifecycle_policy"`
	Attachment  *struct {
		ServiceID string `json:"service_id"`
		MountPath string `json:"mount_path"`
		Status    string `json:"status"`
	} `json:"attachment"`
}

// CronWorker sends a payload to a destination on a schedule.
type CronWorker struct {
	ID              string          `json:"id"`
	ProjectID       string          `json:"project_id"`
	Name            string          `json:"name"`
	Slug            string          `json:"slug"`
	Schedule        string          `json:"schedule"`
	Timezone        string          `json:"timezone"`
	Destination     Destination     `json:"destination_ref"`
	PayloadTemplate json.RawMessage `json:"payload_template"`
	Status          string          `json:"status"`
	TimeoutSeconds  int64           `json:"timeout_seconds"`
	MaxRetries      int64           `json:"max_retries"`
}

// Destination is where a cron worker delivers; the fields used depend on its type.
type Destination struct {
	Type              string            `json:"type"`
	ServiceEndpointID string            `json:"serviceEndpointId,omitempty"`
	Path              string            `json:"path,omitempty"`
	Headers           map[string]string `json:"headers,omitempty"`
	CatalogServiceID  string            `json:"catalogServiceId,omitempty"`
	Subject           string            `json:"subject,omitempty"`
	Channel           string            `json:"channel,omitempty"`
	Exchange          string            `json:"exchange,omitempty"`
	RoutingKey        string            `json:"routingKey,omitempty"`
	RequireRoutable   bool              `json:"requireRoutable,omitempty"`
}

// GithubRepository is a repository the account can deploy from.
type GithubRepository struct {
	ID             int64  `json:"id"`
	FullName       string `json:"full_name"`
	DefaultBranch  string `json:"default_branch"`
	Private        bool   `json:"private"`
	HTMLURL        string `json:"html_url"`
	InstallationID int64  `json:"installation_id"`
}

// path builds a path from a format whose arguments are escaped.
func path(format string, ids ...string) string {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = url.PathEscape(id)
	}
	return fmt.Sprintf(format, args...)
}

func notFound(code, message string) error {
	return &Error{StatusCode: http.StatusNotFound, Code: code, Message: message}
}

// listPages reads every page of a list.
func listPages[T any](ctx context.Context, c *Client, p string) ([]T, error) {
	var all []T
	for page := 1; ; page++ {
		var out struct {
			Data []T `json:"data"`
			Meta struct {
				HasNext bool `json:"has_next"`
			} `json:"meta"`
		}
		if err := c.do(ctx, http.MethodGet, fmt.Sprintf("%s?page=%d&limit=100", p, page), nil, &out); err != nil {
			return nil, err
		}
		all = append(all, out.Data...)
		if !out.Meta.HasNext {
			return all, nil
		}
	}
}

// GetAccount returns the account behind the API key.
func (c *Client) GetAccount(ctx context.Context) (*Account, error) {
	return call[*Account](ctx, c, http.MethodGet, "/auth/me", nil)
}

// ListProjects returns every project of the account.
func (c *Client) ListProjects(ctx context.Context) ([]Project, error) {
	return listPages[Project](ctx, c, "/projects")
}

// CreateProject creates a project.
func (c *Client) CreateProject(ctx context.Context, body Fields) (*Project, error) {
	return call[*Project](ctx, c, http.MethodPost, "/projects", body)
}

// GetProject returns a project.
func (c *Client) GetProject(ctx context.Context, id string) (*Project, error) {
	return call[*Project](ctx, c, http.MethodGet, path("/projects/%s", id), nil)
}

// UpdateProject changes the fields sent.
func (c *Client) UpdateProject(ctx context.Context, id string, body Fields) (*Project, error) {
	return call[*Project](ctx, c, http.MethodPatch, path("/projects/%s", id), body)
}

// DeleteProject starts the deletion of a project.
func (c *Client) DeleteProject(ctx context.Context, id string) error {
	return c.exec(ctx, http.MethodDelete, path("/projects/%s", id), nil)
}

// ListServices returns every service of a project.
func (c *Client) ListServices(ctx context.Context, projectID string) ([]Service, error) {
	return listPages[Service](ctx, c, path("/projects/%s/services", projectID))
}

// CreateService creates an application service.
func (c *Client) CreateService(ctx context.Context, projectID string, body Fields) (*Service, error) {
	return call[*Service](ctx, c, http.MethodPost, path("/projects/%s/services", projectID), body)
}

// GetService returns an application or catalog service.
func (c *Client) GetService(ctx context.Context, projectID, id string) (*Service, error) {
	return call[*Service](ctx, c, http.MethodGet, path("/projects/%s/services/%s", projectID, id), nil)
}

// UpdateService changes the fields sent. The setting is empty, or one of the
// settings with an operation of its own: port, http-protocol, build-method or image.
func (c *Client) UpdateService(ctx context.Context, projectID, id, setting string, body Fields) error {
	p := path("/projects/%s/services/%s", projectID, id)
	if setting != "" {
		p += "/" + setting
	}
	return c.exec(ctx, http.MethodPatch, p, body)
}

// DeleteService starts the deletion of an application service.
func (c *Client) DeleteService(ctx context.Context, projectID, id string) error {
	return c.exec(ctx, http.MethodDelete, path("/projects/%s/services/%s", projectID, id), nil)
}

// UpdateEndpoint turns an endpoint on or off.
func (c *Client) UpdateEndpoint(ctx context.Context, projectID, serviceID, endpointID string, enabled bool) error {
	return c.exec(ctx, http.MethodPatch, path("/projects/%s/services/%s/endpoints/%s", projectID, serviceID, endpointID), Fields{"is_enabled": enabled})
}

// GetSizing returns the size and scaling of a service.
func (c *Client) GetSizing(ctx context.Context, projectID, id string) (*Sizing, error) {
	return call[*Sizing](ctx, c, http.MethodGet, path("/projects/%s/services/%s/sizing", projectID, id), nil)
}

// UpdateSizing replaces the size and scaling of a service.
func (c *Client) UpdateSizing(ctx context.Context, projectID, id string, s Sizing) error {
	return c.exec(ctx, http.MethodPut, path("/projects/%s/services/%s/sizing", projectID, id), s)
}

// ListVariables returns the environment variables of a service.
func (c *Client) ListVariables(ctx context.Context, projectID, id string) ([]Variable, error) {
	v, err := call[variables](ctx, c, http.MethodGet, path("/projects/%s/services/%s/env", projectID, id), nil)
	return v.Variables, err
}

// ReplaceVariables replaces every environment variable of a service.
func (c *Client) ReplaceVariables(ctx context.Context, projectID, id string, v []Variable) error {
	return c.exec(ctx, http.MethodPut, path("/projects/%s/services/%s/env", projectID, id), variables{Variables: v})
}

// LatestDeployment returns the newest deployment of a service, or nil.
func (c *Client) LatestDeployment(ctx context.Context, projectID, serviceID string) (*Deployment, error) {
	d, err := call[[]Deployment](ctx, c, http.MethodGet, path("/projects/%s/services/%s/deployments", projectID, serviceID)+"?limit=1", nil)
	if err != nil || len(d) == 0 {
		return nil, err
	}
	return &d[0], nil
}

// CreateDeployment deploys a service with its current settings.
func (c *Client) CreateDeployment(ctx context.Context, projectID, serviceID string) error {
	return c.exec(ctx, http.MethodPost, path("/projects/%s/services/%s/deployments", projectID, serviceID), Fields{})
}

// GetCatalogItem returns a catalog item.
func (c *Client) GetCatalogItem(ctx context.Context, slug string) (*CatalogItem, error) {
	return call[*CatalogItem](ctx, c, http.MethodGet, path("/catalog/%s", slug), nil)
}

// CreateCatalogService deploys a catalog item.
func (c *Client) CreateCatalogService(ctx context.Context, projectID string, body Fields) (*Service, error) {
	return call[*Service](ctx, c, http.MethodPost, path("/projects/%s/catalog-services", projectID), body)
}

// UpdateCatalogService changes the version or settings of a catalog service.
func (c *Client) UpdateCatalogService(ctx context.Context, projectID, id string, body Fields) error {
	return c.exec(ctx, http.MethodPatch, path("/projects/%s/catalog-services/%s", projectID, id), body)
}

// ResizeCatalogService grows the storage of a catalog service.
func (c *Client) ResizeCatalogService(ctx context.Context, projectID, id string, sizeGi int64) error {
	return c.exec(ctx, http.MethodPatch, path("/projects/%s/catalog-services/%s/resize", projectID, id), Fields{"new_size_gi": sizeGi})
}

// DeleteCatalogService starts the deletion of a catalog service and its data.
func (c *Client) DeleteCatalogService(ctx context.Context, projectID, id string) error {
	return c.exec(ctx, http.MethodDelete, path("/projects/%s/catalog-services/%s", projectID, id), nil)
}

// GetCredentials returns the connection details of a catalog service.
func (c *Client) GetCredentials(ctx context.Context, projectID, id string) (*Credentials, error) {
	return call[*Credentials](ctx, c, http.MethodGet, path("/projects/%s/catalog-services/%s/credentials", projectID, id), nil)
}

// GetManagedDatabase returns the settings of a managed database.
func (c *Client) GetManagedDatabase(ctx context.Context, projectID, id string) (*ManagedDatabase, error) {
	return call[*ManagedDatabase](ctx, c, http.MethodGet, path("/projects/%s/catalog-services/%s/managed-database", projectID, id), nil)
}

// UpdateManagedDatabase changes the settings sent.
func (c *Client) UpdateManagedDatabase(ctx context.Context, projectID, id string, body Fields) error {
	return c.exec(ctx, http.MethodPatch, path("/projects/%s/catalog-services/%s/managed-database", projectID, id), body)
}

// GetPublicAccess returns the public access of a database.
func (c *Client) GetPublicAccess(ctx context.Context, projectID, id string) (*PublicAccess, error) {
	return call[*PublicAccess](ctx, c, http.MethodGet, path("/projects/%s/catalog-services/%s/public-access", projectID, id), nil)
}

// UpdatePublicAccess replaces the public access of a database.
func (c *Client) UpdatePublicAccess(ctx context.Context, projectID, id string, enabled bool, cidrs []string) (*PublicAccess, error) {
	return call[*PublicAccess](ctx, c, http.MethodPut, path("/projects/%s/catalog-services/%s/public-access", projectID, id), Fields{"enabled": enabled, "allowed_cidrs": cidrs})
}

// AddDomain adds a custom domain to a service.
func (c *Client) AddDomain(ctx context.Context, projectID, serviceID string, body Fields) (*Domain, error) {
	return call[*Domain](ctx, c, http.MethodPost, path("/projects/%s/services/%s/domains", projectID, serviceID), body)
}

// GetDomain returns a domain of a service.
func (c *Client) GetDomain(ctx context.Context, projectID, serviceID, id string) (*Domain, error) {
	all, err := call[[]Domain](ctx, c, http.MethodGet, path("/projects/%s/services/%s/domains", projectID, serviceID), nil)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].ID == id && all[i].Status != "deleted" {
			return &all[i], nil
		}
	}
	return nil, notFound("DOMAIN_NOT_FOUND", "Domain "+id+" does not exist on this service.")
}

// RemoveDomain removes a domain from a service.
func (c *Client) RemoveDomain(ctx context.Context, projectID, serviceID, id string) error {
	return c.exec(ctx, http.MethodDelete, path("/projects/%s/services/%s/domains/%s", projectID, serviceID, id), nil)
}

// CreateDNSZone adds a domain to Guara DNS.
func (c *Client) CreateDNSZone(ctx context.Context, projectID, name string) (*DNSZone, error) {
	return call[*DNSZone](ctx, c, http.MethodPost, path("/projects/%s/dns-zones", projectID), Fields{"name": name})
}

// FindDNSZone returns the first live zone that matches.
func (c *Client) FindDNSZone(ctx context.Context, match func(*DNSZone) bool) (*DNSZone, error) {
	all, err := call[struct {
		Zones []DNSZone `json:"zones"`
	}](ctx, c, http.MethodGet, "/dns-zones", nil)
	if err != nil {
		return nil, err
	}
	for i := range all.Zones {
		if all.Zones[i].Status != "deleted" && match(&all.Zones[i]) {
			return &all.Zones[i], nil
		}
	}
	return nil, notFound("DNS_ZONE_NOT_FOUND", "The DNS zone does not exist in the projects of this account.")
}

// DeleteDNSZone removes a domain from Guara DNS.
func (c *Client) DeleteDNSZone(ctx context.Context, projectID, id string) error {
	return c.exec(ctx, http.MethodDelete, path("/projects/%s/dns-zones/%s", projectID, id), nil)
}

// CreateDNSRecord adds a record to a zone.
func (c *Client) CreateDNSRecord(ctx context.Context, projectID, zoneID string, r DNSRecord) (*DNSRecord, error) {
	return call[*DNSRecord](ctx, c, http.MethodPost, path("/projects/%s/dns-zones/%s/records", projectID, zoneID), r)
}

// GetDNSRecord returns a record of a zone.
func (c *Client) GetDNSRecord(ctx context.Context, projectID, zoneID, id string) (*DNSRecord, error) {
	all, err := call[struct {
		Records []DNSRecord `json:"records"`
	}](ctx, c, http.MethodGet, path("/projects/%s/dns-zones/%s/records", projectID, zoneID), nil)
	if err != nil {
		return nil, err
	}
	for i := range all.Records {
		if all.Records[i].ID == id {
			return &all.Records[i], nil
		}
	}
	return nil, notFound("DNS_RECORD_NOT_FOUND", "DNS record "+id+" does not exist in this zone.")
}

// UpdateDNSRecord replaces a record of a zone.
func (c *Client) UpdateDNSRecord(ctx context.Context, projectID, zoneID, id string, r DNSRecord) (*DNSRecord, error) {
	return call[*DNSRecord](ctx, c, http.MethodPut, path("/projects/%s/dns-zones/%s/records/%s", projectID, zoneID, id), r)
}

// DeleteDNSRecord removes a record from a zone.
func (c *Client) DeleteDNSRecord(ctx context.Context, projectID, zoneID, id string) error {
	return c.exec(ctx, http.MethodDelete, path("/projects/%s/dns-zones/%s/records/%s", projectID, zoneID, id), nil)
}

// CreateVolume creates a detached volume.
func (c *Client) CreateVolume(ctx context.Context, projectID string, body Fields) (*Volume, error) {
	return call[*Volume](ctx, c, http.MethodPost, path("/projects/%s/volumes", projectID), body)
}

// ListVolumes returns the volumes of a project.
func (c *Client) ListVolumes(ctx context.Context, projectID string) ([]Volume, error) {
	all, err := call[struct {
		Volumes []Volume `json:"volumes"`
	}](ctx, c, http.MethodGet, path("/projects/%s/volumes", projectID), nil)
	return all.Volumes, err
}

// GetVolume returns a volume of a project.
func (c *Client) GetVolume(ctx context.Context, projectID, id string) (*Volume, error) {
	all, err := c.ListVolumes(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].ID == id && all[i].Status != "deleted" {
			return &all[i], nil
		}
	}
	return nil, notFound("VOLUME_NOT_FOUND", "Volume "+id+" does not exist in this project.")
}

// UpdateVolume changes the name or description of a volume.
func (c *Client) UpdateVolume(ctx context.Context, projectID, id string, body Fields) error {
	return c.exec(ctx, http.MethodPatch, path("/projects/%s/volumes/%s", projectID, id), body)
}

// VolumeAction runs attach, detach, move or resize on a volume.
func (c *Client) VolumeAction(ctx context.Context, projectID, id, action string, body any) error {
	return c.exec(ctx, http.MethodPost, path("/projects/%s/volumes/%s/%s", projectID, id, action), body)
}

// DeleteVolume starts the deletion of a detached volume and its data.
func (c *Client) DeleteVolume(ctx context.Context, projectID, id string) error {
	return c.exec(ctx, http.MethodDelete, path("/projects/%s/volumes/%s", projectID, id), nil)
}

// CreateCronWorker creates a cron worker.
func (c *Client) CreateCronWorker(ctx context.Context, projectID string, body Fields) (*CronWorker, error) {
	return call[*CronWorker](ctx, c, http.MethodPost, path("/projects/%s/cron-workers", projectID), body)
}

// GetCronWorker returns a cron worker.
func (c *Client) GetCronWorker(ctx context.Context, projectID, id string) (*CronWorker, error) {
	return call[*CronWorker](ctx, c, http.MethodGet, path("/projects/%s/cron-workers/%s", projectID, id), nil)
}

// UpdateCronWorker changes a cron worker.
func (c *Client) UpdateCronWorker(ctx context.Context, projectID, id string, body Fields) (*CronWorker, error) {
	return call[*CronWorker](ctx, c, http.MethodPatch, path("/projects/%s/cron-workers/%s", projectID, id), body)
}

// SuspendCronWorker pauses or resumes a cron worker.
func (c *Client) SuspendCronWorker(ctx context.Context, projectID, id string, suspend bool) (*CronWorker, error) {
	action := "resume"
	if suspend {
		action = "suspend"
	}
	return call[*CronWorker](ctx, c, http.MethodPost, path("/projects/%s/cron-workers/%s/", projectID, id)+action, nil)
}

// DeleteCronWorker deletes a cron worker.
func (c *Client) DeleteCronWorker(ctx context.Context, projectID, id string) error {
	return c.exec(ctx, http.MethodDelete, path("/projects/%s/cron-workers/%s", projectID, id), nil)
}

// FindGithubRepository returns a connected repository by its owner/name.
func (c *Client) FindGithubRepository(ctx context.Context, fullName string) (*GithubRepository, error) {
	_, name, _ := strings.Cut(fullName, "/")
	for page := 1; ; page++ {
		repos, err := call[[]GithubRepository](ctx, c, http.MethodGet, fmt.Sprintf("/github/repos?per_page=100&page=%d&search=%s", page, url.QueryEscape(name)), nil)
		if err != nil {
			return nil, err
		}
		if i := slices.IndexFunc(repos, func(r GithubRepository) bool { return strings.EqualFold(r.FullName, fullName) }); i >= 0 {
			return &repos[i], nil
		}
		if len(repos) < 100 {
			return nil, notFound("GITHUB_REPOSITORY_NOT_FOUND", "No connected GitHub installation has access to "+fullName+".")
		}
	}
}
