package webhook

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/osmman/nono-approver/internal/review"
)

const dnsLabel = `[a-z0-9](?:[-a-z0-9]*[a-z0-9])?`

var (
	kubeRoute  = regexp.MustCompile(`^kube[0-9]+$`)
	clusterURL = regexp.MustCompile(`^https://[a-zA-Z0-9][a-zA-Z0-9.-]*(:[1-9][0-9]{0,4})?$`)
	kubeLabel  = regexp.MustCompile(`^` + dnsLabel + `$`)
	kubeName   = regexp.MustCompile(`^` + dnsLabel + `(?:\.` + dnsLabel + `)*$`)
)

type kubernetesTarget struct {
	apiVersion, namespace, resource, name, subresource string
}

// Interpret only literal resource paths. Discovery, encoded segments and
// nonstandard suffixes keep the generic review with its full request target.
func parseKubernetesPath(path string) (kubernetesTarget, bool) {
	var k kubernetesTarget
	parts := strings.SplitN(path, "/", 10)
	switch {
	case strings.HasPrefix(path, "/api/v1/"):
		k.apiVersion, parts = "v1", parts[3:]
	case strings.HasPrefix(path, "/apis/") && len(parts) >= 5 && kubeName.MatchString(parts[2]) && kubeLabel.MatchString(parts[3]):
		k.apiVersion, parts = parts[2]+"/"+parts[3], parts[4:]
	default:
		return k, false
	}
	// A Namespace is itself a core resource with status and finalize subresources.
	if len(parts) >= 3 && parts[0] == "namespaces" &&
		!(k.apiVersion == "v1" && (parts[2] == "status" || parts[2] == "finalize")) {
		if !kubeLabel.MatchString(parts[1]) {
			return k, false
		}
		k.namespace, parts = parts[1], parts[2:]
	}
	if len(parts) > 3 || !kubeLabel.MatchString(parts[0]) {
		return k, false
	}
	k.resource = parts[0]
	if len(parts) >= 2 {
		if !kubeName.MatchString(parts[1]) {
			return k, false
		}
		k.name = parts[1]
	}
	if len(parts) == 3 {
		if !kubeLabel.MatchString(parts[2]) {
			return k, false
		}
		k.subresource = parts[2]
	}
	return k, true
}

func (k kubernetesTarget) describe(p *review.Prompt, method, upstream, path string) {
	var action string
	switch method {
	case "GET":
		action = "Read"
		p.NoticeTitle = "Review the requested access"
		p.Notice = "One request can return multiple objects or open a stream."
		// GET can also negotiate a connection, including remote execution.
		if k.subresource != "" {
			action = "Access"
			p.Notice = "A subresource request can open a stream or start an interactive session."
		}
	case "POST":
		if k.subresource != "" {
			action = "Invoke"
		} else if k.name == "" {
			action = "Create"
			p.NoticeTitle = "Object details unavailable"
			p.Notice = "The name and configuration are in the request body, which nono does not send."
		} else {
			return
		}
	case "PATCH", "PUT":
		if k.name == "" {
			return
		}
		action = "Patch"
		if method == "PUT" {
			action = "Update"
		}
		if k.subresource == "scale" {
			action = "Scale"
			p.NoticeTitle = "Requested replica count unavailable"
			p.Notice = "Nono does not send the request body. This could scale the workload to zero."
		}
	case "DELETE":
		action = "Delete"
		p.NoticeTitle = "Deletion requested"
		p.Notice = "Deletion may also remove dependent objects. The request body is unavailable."
		if k.name == "" {
			action = "Delete collection"
			p.NoticeTitle = "This may delete multiple objects"
		}
	default:
		return
	}

	if k.namespace == "" {
		k.namespace = "(none in path)"
	}
	target := k.resource
	fields := []review.Field{{Label: "Namespace", Value: k.namespace}, {Label: "Resource", Value: k.resource}}
	if k.name != "" {
		target += "/" + k.name
		fields = append(fields, review.Field{Label: "Name", Value: k.name})
	}
	if k.subresource != "" {
		target += "/" + k.subresource
		fields = append(fields, review.Field{Label: "Subresource", Value: k.subresource})
	}
	fields = append(fields, review.Field{Label: "API version", Value: k.apiVersion})
	if _, query, ok := strings.Cut(path, "?"); ok {
		fields = append(fields, review.Field{Label: "Query", Value: strconv.QuoteToASCII(query)})
	}
	p.Subject = action + " " + target
	p.QueueScope = k.namespace + " @ " + strings.TrimPrefix(upstream, "https://")
	p.Summary = "Kubernetes · " + p.Subject
	p.Target = method + "  " + upstream
	p.Sections = []review.Section{{Title: "Kubernetes", Fields: fields}}
}
