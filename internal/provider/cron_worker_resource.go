// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vicotrbb/terraform-provider-guaracloud/internal/client"
)

var (
	_ resource.ResourceWithImportState      = &cronWorkerResource{}
	_ resource.ResourceWithConfigValidators = &cronWorkerResource{}
)

type cronWorkerResource struct{ resourceBase }

type cronWorkerModel struct {
	ID              types.String         `tfsdk:"id"`
	ProjectID       types.String         `tfsdk:"project_id"`
	Name            types.String         `tfsdk:"name"`
	Schedule        types.String         `tfsdk:"schedule"`
	Timezone        types.String         `tfsdk:"timezone"`
	PayloadTemplate jsontypes.Normalized `tfsdk:"payload_template"`
	TimeoutSeconds  types.Int64          `tfsdk:"timeout_seconds"`
	MaxRetries      types.Int64          `tfsdk:"max_retries"`
	Suspended       types.Bool           `tfsdk:"suspended"`
	HTTP            *cronHTTPModel       `tfsdk:"http"`
	NATS            *cronNATSModel       `tfsdk:"nats"`
	Redis           *cronChannelModel    `tfsdk:"redis"`
	Valkey          *cronChannelModel    `tfsdk:"valkey"`
	Postgres        *cronChannelModel    `tfsdk:"postgres"`
	RabbitMQ        *cronRabbitMQModel   `tfsdk:"rabbitmq"`
	Slug            types.String         `tfsdk:"slug"`
}

type cronHTTPModel struct {
	EndpointID types.String `tfsdk:"endpoint_id"`
	Path       types.String `tfsdk:"path"`
	Headers    types.Map    `tfsdk:"headers"`
}

type cronNATSModel struct {
	ServiceID types.String `tfsdk:"service_id"`
	Subject   types.String `tfsdk:"subject"`
}

type cronChannelModel struct {
	ServiceID types.String `tfsdk:"service_id"`
	Channel   types.String `tfsdk:"channel"`
}

type cronRabbitMQModel struct {
	ServiceID       types.String `tfsdk:"service_id"`
	Exchange        types.String `tfsdk:"exchange"`
	RoutingKey      types.String `tfsdk:"routing_key"`
	RequireRoutable types.Bool   `tfsdk:"require_routable"`
}

func (m *cronWorkerModel) destination(ctx context.Context) (d client.Destination, diags diag.Diagnostics) {
	channel := func(kind string, c *cronChannelModel) client.Destination {
		return client.Destination{Type: kind, CatalogServiceID: c.ServiceID.ValueString(), Channel: c.Channel.ValueString()}
	}
	switch {
	case m.HTTP != nil:
		d = client.Destination{Type: "http", ServiceEndpointID: m.HTTP.EndpointID.ValueString(), Path: m.HTTP.Path.ValueString()}
		if !m.HTTP.Headers.IsNull() {
			diags = m.HTTP.Headers.ElementsAs(ctx, &d.Headers, false)
		}
	case m.NATS != nil:
		d = client.Destination{Type: "nats", CatalogServiceID: m.NATS.ServiceID.ValueString(), Subject: m.NATS.Subject.ValueString()}
	case m.Redis != nil:
		d = channel("redis", m.Redis)
	case m.Valkey != nil:
		d = channel("valkey", m.Valkey)
	case m.Postgres != nil:
		d = channel("postgres", m.Postgres)
	case m.RabbitMQ != nil:
		d = client.Destination{
			Type: "rabbitmq", CatalogServiceID: m.RabbitMQ.ServiceID.ValueString(), Exchange: m.RabbitMQ.Exchange.ValueString(),
			RoutingKey: m.RabbitMQ.RoutingKey.ValueString(), RequireRoutable: m.RabbitMQ.RequireRoutable.ValueBool(),
		}
	}
	return d, diags
}

func (m *cronWorkerModel) set(ctx context.Context, w *client.CronWorker) (diags diag.Diagnostics) {
	m.ID = types.StringValue(w.ID)
	m.Name = types.StringValue(w.Name)
	m.Slug = types.StringValue(w.Slug)
	m.Schedule = types.StringValue(w.Schedule)
	m.Timezone = types.StringValue(w.Timezone)
	m.TimeoutSeconds = types.Int64Value(w.TimeoutSeconds)
	m.MaxRetries = types.Int64Value(w.MaxRetries)
	m.Suspended = types.BoolValue(w.Status == "suspended")
	m.PayloadTemplate = jsontypes.NewNormalizedValue(string(w.PayloadTemplate))

	configuredHeaders := m.HTTP != nil && !m.HTTP.Headers.IsNull()
	m.HTTP, m.NATS, m.Redis, m.Valkey, m.Postgres, m.RabbitMQ = nil, nil, nil, nil, nil, nil
	d := w.Destination
	serviceID := types.StringValue(d.CatalogServiceID)
	channel := &cronChannelModel{ServiceID: serviceID, Channel: types.StringValue(d.Channel)}
	switch d.Type {
	case "http":
		m.HTTP = &cronHTTPModel{EndpointID: types.StringValue(d.ServiceEndpointID), Path: types.StringValue(d.Path), Headers: types.MapNull(types.StringType)}
		if configuredHeaders || len(d.Headers) > 0 {
			if d.Headers == nil {
				d.Headers = map[string]string{}
			}
			m.HTTP.Headers, diags = types.MapValueFrom(ctx, types.StringType, d.Headers)
		}
	case "nats":
		m.NATS = &cronNATSModel{ServiceID: serviceID, Subject: types.StringValue(d.Subject)}
	case "redis":
		m.Redis = channel
	case "valkey":
		m.Valkey = channel
	case "postgres":
		m.Postgres = channel
	case "rabbitmq":
		m.RabbitMQ = &cronRabbitMQModel{ServiceID: serviceID, Exchange: types.StringValue(d.Exchange), RoutingKey: types.StringValue(d.RoutingKey), RequireRoutable: types.BoolValue(d.RequireRoutable)}
	}
	return diags
}

// fields is the body of both the create and the update. The update resets the
// fields it does not get, so it always takes all of them.
func (m *cronWorkerModel) fields(ctx context.Context) (client.Fields, diag.Diagnostics) {
	d, diags := m.destination(ctx)
	return client.Fields{
		"name":             m.Name.ValueString(),
		"schedule":         m.Schedule.ValueString(),
		"timezone":         m.Timezone.ValueString(),
		"destination_ref":  d,
		"payload_template": json.RawMessage(m.PayloadTemplate.ValueString()),
		"timeout_seconds":  m.TimeoutSeconds.ValueInt64(),
		"max_retries":      m.MaxRetries.ValueInt64(),
	}, diags
}

func (r *cronWorkerResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cron_worker"
}

func (r *cronWorkerResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	name := func(description, pattern string, longest int) schema.StringAttribute {
		return schema.StringAttribute{
			MarkdownDescription: description,
			Required:            true,
			Validators: []validator.String{
				stringvalidator.LengthBetween(1, longest),
				stringvalidator.RegexMatches(regexp.MustCompile(pattern), "has characters that are not allowed"),
			},
		}
	}
	destination := func(description string, attributes map[string]schema.Attribute) schema.SingleNestedAttribute {
		return schema.SingleNestedAttribute{
			MarkdownDescription: description + " Exactly one destination must be set; changing its kind creates a new cron worker.",
			Optional:            true,
			PlanModifiers:       []planmodifier.Object{replaceIfAddedOrRemoved()},
			Attributes:          attributes,
		}
	}
	serviceID := schema.StringAttribute{MarkdownDescription: "ID of the catalog service, in the same project.", Required: true}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A cron worker: on a schedule, it sends a JSON payload to a web service of the project or publishes it to one of its catalog services.",
		Attributes: map[string]schema.Attribute{
			"id":         idAttribute("Cron worker ID."),
			"project_id": parentIDAttribute("ID of the project."),
			"name": schema.StringAttribute{
				MarkdownDescription: "Name, up to 100 characters.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 100)},
			},
			"schedule": schema.StringAttribute{
				MarkdownDescription: "Cron expression with five fields, such as `0 3 * * *`.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthAtMost(100),
					stringvalidator.RegexMatches(regexp.MustCompile(`^\S+( \S+){4}$`), "must have five fields separated by one space"),
				},
			},
			"timezone": schema.StringAttribute{
				MarkdownDescription: "IANA time zone of the schedule, such as `America/Sao_Paulo`. Defaults to `UTC`.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("UTC"),
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 64)},
			},
			"payload_template": schema.StringAttribute{
				MarkdownDescription: "JSON object sent on each run; use `jsonencode`. Strings can use `{{run_at}}`, `{{run_id}}`, `{{worker_id}}`, `{{project_id}}` and `{{worker_name}}`. Defaults to `{}`.",
				CustomType:          jsontypes.NormalizedType{},
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("{}"),
				Validators:          []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^\s*\{`), "must be a JSON object")},
			},
			"timeout_seconds": schema.Int64Attribute{
				MarkdownDescription: "How long each attempt may take, from 5 to 300 seconds. Defaults to `30`.",
				Optional:            true,
				Computed:            true,
				Default:             int64default.StaticInt64(30),
				Validators:          []validator.Int64{int64validator.Between(5, 300)},
			},
			"max_retries": schema.Int64Attribute{
				MarkdownDescription: "Maximum attempts per run, the first one included, from 1 to 5. Defaults to `3`.",
				Optional:            true,
				Computed:            true,
				Default:             int64default.StaticInt64(3),
				Validators:          []validator.Int64{int64validator.Between(1, 5)},
			},
			"suspended": schema.BoolAttribute{
				MarkdownDescription: "Pauses the schedule. Defaults to `false`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
			"http": destination("Sends the payload to a web service of the project.", map[string]schema.Attribute{
				"endpoint_id": schema.StringAttribute{MarkdownDescription: "ID of the private endpoint of the service: `private_endpoint_id` of `guaracloud_service`.", Required: true},
				"path": schema.StringAttribute{
					MarkdownDescription: "Path of the request. Defaults to `/`.",
					Optional:            true,
					Computed:            true,
					Default:             stringdefault.StaticString("/"),
					Validators:          []validator.String{stringvalidator.LengthAtMost(2048), stringvalidator.RegexMatches(regexp.MustCompile(`^/\S*$`), "must start with / and have no spaces")},
				},
				"headers": schema.MapAttribute{
					MarkdownDescription: "Extra headers, up to 32. `Host`, `Authorization` and `Cookie` are among those not allowed.",
					ElementType:         types.StringType,
					Optional:            true,
					Sensitive:           true,
					Validators:          []validator.Map{mapvalidator.SizeAtMost(32), mapvalidator.NoNullValues()},
				},
			}),
			"nats": destination("Publishes the payload to a NATS subject.", map[string]schema.Attribute{
				"service_id": serviceID,
				"subject":    name("Subject.", `^[A-Za-z0-9_\-.]+$`, 255),
			}),
			"redis": destination("Publishes the payload to a Redis Pub/Sub channel.", map[string]schema.Attribute{
				"service_id": serviceID,
				"channel":    name("Channel.", `^[A-Za-z0-9_\-.:]+$`, 255),
			}),
			"valkey": destination("Publishes the payload to a Valkey Pub/Sub channel.", map[string]schema.Attribute{
				"service_id": serviceID,
				"channel":    name("Channel.", `^[A-Za-z0-9_\-.:]+$`, 255),
			}),
			"postgres": destination("Sends the payload to a PostgreSQL `NOTIFY` channel.", map[string]schema.Attribute{
				"service_id": serviceID,
				"channel":    name("Channel, a PostgreSQL identifier.", `^[A-Za-z_][A-Za-z0-9_]*$`, 63),
			}),
			"rabbitmq": destination("Publishes the payload to a RabbitMQ exchange.", map[string]schema.Attribute{
				"service_id":  serviceID,
				"exchange":    name("Exchange.", `^[A-Za-z0-9_\-.:]+$`, 255),
				"routing_key": name("Routing key.", `^[A-Za-z0-9_\-.:]+$`, 255),
				"require_routable": schema.BoolAttribute{
					MarkdownDescription: "Fails the run if no queue receives the message. Defaults to `false`.",
					Optional:            true,
					Computed:            true,
					Default:             booldefault.StaticBool(false),
				},
			}),
			"slug": schema.StringAttribute{
				MarkdownDescription: "Short name derived from the name. The `guara` CLI takes it.",
				Computed:            true,
			},
		},
	}
}

func (r *cronWorkerResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{resourcevalidator.ExactlyOneOf(
		path.MatchRoot("http"), path.MatchRoot("nats"), path.MatchRoot("redis"),
		path.MatchRoot("valkey"), path.MatchRoot("postgres"), path.MatchRoot("rabbitmq"),
	)}
}

func (r *cronWorkerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m cronWorkerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	suspend := m.Suspended.ValueBool()
	body, diags := m.fields(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	d, _ := body["destination_ref"].(client.Destination)
	body["destination_type"] = d.Type
	w, err := r.client.CreateCronWorker(ctx, m.ProjectID.ValueString(), body)
	if err != nil {
		resp.Diagnostics.AddError("Could not create the cron worker", err.Error())
		return
	}
	resp.Diagnostics.Append(m.set(ctx, w)...)
	if suspend {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
		if w, err = r.client.SuspendCronWorker(ctx, m.ProjectID.ValueString(), w.ID, true); err != nil {
			resp.Diagnostics.AddError("The cron worker was created but could not be suspended", err.Error())
			return
		}
		resp.Diagnostics.Append(m.set(ctx, w)...)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *cronWorkerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m cronWorkerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	w, err := r.client.GetCronWorker(ctx, m.ProjectID.ValueString(), m.ID.ValueString())
	if client.IsNotFound(err) || (err == nil && isDeleted(w.Status)) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the cron worker", err.Error())
		return
	}
	resp.Diagnostics.Append(m.set(ctx, w)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *cronWorkerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state cronWorkerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	suspend := plan.Suspended.ValueBool()
	body, diags := plan.fields(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	w, err := r.client.UpdateCronWorker(ctx, plan.ProjectID.ValueString(), plan.ID.ValueString(), body)
	if err != nil {
		resp.Diagnostics.AddError("Could not update the cron worker", err.Error())
		return
	}
	resp.Diagnostics.Append(plan.set(ctx, w)...)
	if suspend != plan.Suspended.ValueBool() {
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
		if w, err = r.client.SuspendCronWorker(ctx, plan.ProjectID.ValueString(), w.ID, suspend); err != nil {
			resp.Diagnostics.AddError("Could not suspend or resume the cron worker", err.Error())
			return
		}
		resp.Diagnostics.Append(plan.set(ctx, w)...)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *cronWorkerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m cronWorkerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteCronWorker(ctx, m.ProjectID.ValueString(), m.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Could not delete the cron worker", err.Error())
	}
}

func (r *cronWorkerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importIDs(ctx, req, resp, "project_id", "id")
}
