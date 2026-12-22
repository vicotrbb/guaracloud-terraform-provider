// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"golang.org/x/net/idna"

	"github.com/vicotrbb/terraform-provider-guaracloud/internal/client"
)

// defaultTimeout bounds the operations without a timeouts attribute.
const defaultTimeout = 15 * time.Minute

// resourceBase gives resources their API client.
type resourceBase struct{ client *client.Client }

func (r *resourceBase) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Got %T. This is a bug in the provider.", req.ProviderData))
		return
	}
	r.client = c
}

// dataSourceBase gives data sources their API client.
type dataSourceBase struct{ client *client.Client }

func (d *dataSourceBase) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Got %T. This is a bug in the provider.", req.ProviderData))
		return
	}
	d.client = c
}

// importIDs splits a slash-separated import ID into the named attributes.
func importIDs(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse, attrs ...string) {
	parts := strings.Split(req.ID, "/")
	valid := len(parts) == len(attrs)
	for _, p := range parts {
		valid = valid && p != ""
	}
	if !valid {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected <%s>, got %q.", strings.Join(attrs, ">/<"), req.ID))
		return
	}
	for i, a := range attrs {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(a), parts[i])...)
	}
}

// waitGone waits for a deletion that the API accepted. status returns the
// lifecycle status of the object.
func waitGone(ctx context.Context, c *client.Client, what string, status func() (string, error)) error {
	return c.Poll(ctx, what+" to be deleted", func() (bool, error) {
		s, err := status()
		var e *client.Error
		// Access ends with the object, so a 403 also means it is gone.
		if client.IsNotFound(err) || (errors.As(err, &e) && e.StatusCode == http.StatusForbidden && e.Code == "FORBIDDEN") {
			return true, nil
		}
		return s == "deleted", err
	})
}

// isDeleted reports whether a lifecycle status means the object is gone or going.
func isDeleted(status string) bool {
	return status == "deleting" || status == "deleted"
}

func idAttribute(description string) schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: description,
		Computed:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}

func parentIDAttribute(description string) schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: description + " Changing it creates a new resource.",
		Required:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
}

// replaceIfAddedOrRemoved replaces the resource when one kind of configuration
// is swapped for another, which the API cannot do in place.
func replaceIfAddedOrRemoved() planmodifier.Object {
	const description = "Adding or removing this block creates a new resource."
	return objectplanmodifier.RequiresReplaceIf(func(_ context.Context, req planmodifier.ObjectRequest, resp *objectplanmodifier.RequiresReplaceIfFuncResponse) {
		resp.RequiresReplace = req.StateValue.IsNull() != req.PlanValue.IsNull()
	}, description, description)
}

// changes reports whether the plan changes any of the attributes. ModifyPlan
// uses it to skip its checks when the resource is replaced, because the
// framework does not tell it which attributes require that.
func changes(ctx context.Context, req resource.ModifyPlanRequest, diags *diag.Diagnostics, attrs ...string) bool {
	for _, a := range attrs {
		var before, after types.String
		diags.Append(req.State.GetAttribute(ctx, path.Root(a), &before)...)
		diags.Append(req.Plan.GetAttribute(ctx, path.Root(a), &after)...)
		if !before.Equal(after) {
			return true
		}
	}
	return false
}

// sameDomain compares names that may be written in Unicode or in ASCII.
func sameDomain(a, b string) bool {
	x, errX := idna.Punycode.ToASCII(a)
	y, errY := idna.Punycode.ToASCII(b)
	return errX == nil && errY == nil && x == y
}

// replaceIfOtherDomain replaces the resource unless both names are the same
// one, as when an imported name in ASCII is written in Unicode.
func replaceIfOtherDomain() planmodifier.String {
	const description = "Changing the name creates a new resource."
	return stringplanmodifier.RequiresReplaceIf(func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
		resp.RequiresReplace = !sameDomain(req.StateValue.ValueString(), req.PlanValue.ValueString())
	}, description, description)
}

// keepUnlessChanged returns the current value while the API reports something
// equivalent to it, so that values the API normalizes do not show as drift.
func keepUnlessChanged(current types.String, api string, equivalent ...*string) types.String {
	if current.IsNull() || current.IsUnknown() {
		return types.StringValue(api)
	}
	for _, e := range equivalent {
		if e != nil && *e == current.ValueString() {
			return current
		}
	}
	return types.StringValue(api)
}

// emptyToNull maps the empty string, which the API uses for a cleared text, to null.
func emptyToNull(s *string) types.String {
	if s == nil || *s == "" {
		return types.StringNull()
	}
	return types.StringValue(*s)
}

// keepNullDefault leaves an attribute that is not configured as null while the
// API reports the default for it.
func keepNullDefault(current types.String, api, def string) types.String {
	if current.IsNull() && api == def {
		return current
	}
	return types.StringValue(api)
}
