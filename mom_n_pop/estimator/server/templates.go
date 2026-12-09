package server

import (
	"encoding/json"
	"html/template"
	"net/http"
	"net/url"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
)

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

func jsonUnmarshal(raw []byte, v any) error { return json.Unmarshal(raw, v) }

func jsonDecode(r *http.Request, v any) error {
	return json.NewDecoder(r.Body).Decode(v)
}

// defaultBatchPolicy bounds UI imports (10k-record ceiling per the
// slice-C contract, single-flight for the reference deployment).
func defaultBatchPolicy() minirun.BatchPolicy {
	return minirun.BatchPolicy{
		MaxItems: 10000, OnError: minirun.OnErrorContinue,
		Lease: time.Minute, MaxDuration: 10 * time.Minute,
		ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1,
	}
}

const baseHTML = `<!doctype html><html><head><meta charset="utf-8"><title>Mom-n-Pop Estimator</title>
<style>body{font-family:sans-serif;max-width:60em;margin:2em auto;padding:0 1em}
nav a{margin-right:1em}table{border-collapse:collapse;width:100%}
td,th{border:1px solid #ccc;padding:.3em .6em;text-align:left}
form.inline{display:inline}label{display:block;margin:.4em 0}.err{color:#a00}</style>
</head><body><nav><a href="/leads">Leads</a><a href="/estimates">Estimates</a>
<a href="/approvals">Approvals</a><a href="/imports">Imports</a>
<a href="/receipts">Receipts</a>
<form class="inline" method="post" action="/logout"><button>Logout</button></form></nav><hr>`

const loginHTML = `{{template "base"}}<h1>Login</h1>
<form method="post" action="/login">
<label>Tenant <input name="tenant"></label>
<label>Principal <input name="principal"></label>
<label>Operator token <input type="password" name="token"></label>
<button>Login</button></form>`

const leadsHTML = `{{template "base"}}<h1>Leads</h1>
<table><tr><th>ID</th><th>Name</th><th>Phone</th><th>Email</th></tr>
{{range .}}<tr><td><a href="/leads/{{.ID | pathescape}}">{{.ID}}</a></td><td>{{.Name}}</td><td>{{.Phone}}</td><td>{{.Email}}</td></tr>{{end}}
</table><h2>New lead</h2>
<form method="post" action="/leads">
<label>Name <input name="name"></label>
<label>Address <input name="address"></label>
<label>Phone <input name="phone"></label>
<label>Email <input name="email"></label>
<button>Create</button></form>`

const leadDetailHTML = `{{template "base"}}<h1>Lead {{.Name}}</h1>
<p>ID {{.ID}} · {{.Address}} · {{.Phone}} · {{.Email}}</p>
<h2>Send follow-up</h2>
<form method="post" action="/leads/{{.ID | pathescape}}/followup">
<label>Channel <select name="channel"><option>sms</option><option>email</option></select></label>
<label>To <input name="to" value="{{.Phone}}"></label>
<button>Send</button></form>`

const estimatesHTML = `{{template "base"}}<h1>Estimates</h1>
<table><tr><th>Key</th><th>Number</th><th>Total (¢)</th><th>Draft</th></tr>
{{range .}}<tr><td><a href="/estimates/{{.Key}}">{{.Key}}</a></td><td>{{.Number}}</td><td>{{.Total}}</td><td>{{.Draft}}</td></tr>{{end}}
</table><h2>New estimate</h2>
<form method="post" action="/estimates">
<label>Idempotency key <input name="key"></label>
<label>Address <input name="address"></label>
<label>Type <select name="type"><option>residential_commercial</option><option>apartment</option></select></label>
<label>Sqft <input name="sqft"></label>
<label>Bedrooms <input name="bedrooms"></label>
<label><input type="checkbox" name="premium"> Premium region</label>
<label>Add-ons (comma-separated) <input name="addons"></label>
<button>Price</button></form>`

const estimateDetailHTML = `{{template "base"}}<h1>Estimate {{.Outcome.Number}}</h1>
<p>Key {{.Key}} · Total {{.Outcome.Total}}¢ · {{.Outcome.Confidence}} · Draft {{.Outcome.Draft}}</p>
<table><tr><th>Description</th><th>Qty</th><th>Unit ¢</th><th>Total ¢</th></tr>
{{range .Outcome.Lines}}<tr><td>{{.Description}}</td><td>{{.Quantity}}</td><td>{{.UnitPrice}}</td><td>{{.Total}}</td></tr>{{end}}
</table><h2>Request approval</h2>
<form method="post" action="/estimates/{{.Key}}/approval">
<label>To <input name="to"></label>
<label>Summary <input name="summary"></label>
<label>Address <input name="address"></label>
<label>Type <select name="type"><option>residential_commercial</option><option>apartment</option></select></label>
<label>Sqft <input name="sqft"></label>
<label>Bedrooms <input name="bedrooms"></label>
<label><input type="checkbox" name="premium"> Premium region</label>
<button>Request approval</button></form>`

const approvalsHTML = `{{template "base"}}<h1>Approvals inbox</h1>
<table><tr><th>Estimate</th><th>Approval</th><th>State</th><th>Decided by</th><th>Action</th></tr>
{{range .}}<tr><td>{{.EstimateKey}}</td><td>{{.ApprovalID}}</td><td>{{.State}}</td><td>{{.DecidedBy}}</td>
<td>{{if eq .State "pending"}}<form class="inline" method="post" action="/approvals/{{.ApprovalID}}/decide">
<input type="hidden" name="verdict" value="approve"><input name="note" placeholder="note"><button>Approve</button></form>
<form class="inline" method="post" action="/approvals/{{.ApprovalID}}/decide">
<input type="hidden" name="verdict" value="deny"><input name="note" placeholder="note"><button>Deny</button></form>{{end}}</td></tr>{{end}}
</table>`

const importsHTML = `{{template "base"}}<h1>Imports</h1>
<table><tr><th>ID</th><th>Name</th><th>Email</th><th>Phone</th></tr>
{{range .}}<tr><td>{{.ID}}</td><td>{{.Name}}</td><td>{{.Email}}</td><td>{{.Phone}}</td></tr>{{end}}
</table><h2>New import</h2>
<form method="post" action="/imports">
<label>Batch ID <input name="batch"></label>
<label>Contacts (JSON array) <textarea name="payload" rows="6" cols="60"></textarea></label>
<button>Import</button></form>`

const receiptsHTML = `{{template "base"}}<h1>Receipts</h1>
<form method="get" action="/receipts"><label>Key filter <input name="key" value=""></label><button>Filter</button></form>
<table><tr><th>Key</th><th>Layer</th><th>Decision</th><th>Reason</th><th>At</th></tr>
{{range .}}<tr><td>{{.Key}}</td><td>{{.Layer}}</td><td>{{.Decision}}</td><td>{{.Reason}}</td><td>{{.At}}</td></tr>{{end}}
</table>`

func buildTemplates() *template.Template {
	t := template.New("base").Funcs(template.FuncMap{
		// Lead IDs are tenant-qualified (contain "/") and must be
		// escaped wherever they appear in a path segment.
		"pathescape": url.PathEscape,
	})
	t = template.Must(t.New("base").Parse(baseHTML))
	t = template.Must(t.New("login").Parse(loginHTML))
	t = template.Must(t.New("leads").Parse(leadsHTML))
	t = template.Must(t.New("lead-detail").Parse(leadDetailHTML))
	t = template.Must(t.New("estimates").Parse(estimatesHTML))
	t = template.Must(t.New("estimate-detail").Parse(estimateDetailHTML))
	t = template.Must(t.New("approvals").Parse(approvalsHTML))
	t = template.Must(t.New("imports").Parse(importsHTML))
	t = template.Must(t.New("receipts").Parse(receiptsHTML))
	return t
}
