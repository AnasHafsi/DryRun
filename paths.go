package main

import "net/http"

// A step on a certification path. Code is the exam code of a question pack
// DryRun has; leave it empty for exams that have no pack yet. Exam codes of
// other certifications are left out on purpose, because vendors change them.
type PathStep struct {
	Name     string
	Level    string
	Why      string
	Code     string
	Optional bool
	Slug     string // filled when DryRun has a pack for this step
}

type Path struct {
	ID    string
	Name  string
	Who   string
	Steps []PathStep
}

var certPaths = []Path{
	{
		ID: "developer", Name: "Developer",
		Who: "You build applications and want to run them well in the cloud.",
		Steps: []PathStep{
			{Name: "AWS Certified Cloud Practitioner", Level: "Foundational", Code: "CLF-C02",
				Why: "Cloud vocabulary, core services, pricing and shared responsibility. Everything else builds on it."},
			{Name: "AWS Certified Developer – Associate", Level: "Associate", Code: "DVA-C03",
				Why: "Building and deploying apps on AWS: Lambda, API Gateway, DynamoDB, CI/CD and secure access with IAM."},
			{Name: "Certified Kubernetes Application Developer (CKAD)", Level: "Hands-on",
				Why: "Running your app on Kubernetes. A practical exam in a live terminal, not multiple choice."},
			{Name: "AWS Certified Solutions Architect – Associate", Level: "Associate", Code: "SAA-C03", Optional: true,
				Why: "Widens your view from one application to the design of a whole system."},
		},
	},
	{
		ID: "devops", Name: "DevOps and platform",
		Who: "You build pipelines, run infrastructure and keep services up.",
		Steps: []PathStep{
			{Name: "AWS Certified Cloud Practitioner", Level: "Foundational", Code: "CLF-C02",
				Why: "The shared starting point: core services, pricing and security basics."},
			{Name: "AWS Certified Solutions Architect – Associate", Level: "Associate", Code: "SAA-C03",
				Why: "Networking, storage, availability and cost. Most DevOps work rests on this."},
			{Name: "AWS Certified CloudOps Engineer – Associate", Level: "Associate", Code: "SOA-C03",
				Why: "Deploying, monitoring and troubleshooting running systems. It replaced the SysOps Administrator exam in 2025."},
			{Name: "AWS Certified DevOps Engineer – Professional", Level: "Professional",
				Why: "CI/CD, infrastructure as code, monitoring and automated recovery at scale. The senior step of this path."},
			{Name: "Certified Kubernetes Administrator (CKA)", Level: "Hands-on", Optional: true,
				Why: "Installing, running and fixing Kubernetes clusters. Practical, in a live terminal."},
			{Name: "HashiCorp Certified: Terraform Associate", Level: "Associate", Optional: true,
				Why: "Infrastructure as code that works on any cloud."},
		},
	},
	{
		ID: "architect", Name: "Cloud architect",
		Who: "You design systems and decide how services fit together.",
		Steps: []PathStep{
			{Name: "AWS Certified Cloud Practitioner", Level: "Foundational", Code: "CLF-C02",
				Why: "Gets the vocabulary and the main services in place."},
			{Name: "AWS Certified Solutions Architect – Associate", Level: "Associate", Code: "SAA-C03",
				Why: "Designing secure, resilient, fast and affordable architectures."},
			{Name: "AWS Certified Solutions Architect – Professional", Level: "Professional",
				Why: "Complex designs: many accounts, migrations and trade-offs between cost and risk."},
			{Name: "AWS Certified Security – Specialty", Level: "Specialty", Optional: true,
				Why: "Deep security design, if protecting data is a large part of your role."},
		},
	},
	{
		ID: "kubernetes", Name: "Kubernetes",
		Who: "You work with containers and clusters, on any cloud.",
		Steps: []PathStep{
			{Name: "Kubernetes and Cloud Native Associate (KCNA)", Level: "Foundational",
				Why: "Concepts and vocabulary, as a multiple-choice exam. A gentle start before the hands-on ones."},
			{Name: "Certified Kubernetes Application Developer (CKAD)", Level: "Hands-on",
				Why: "Building and running applications on a cluster."},
			{Name: "Certified Kubernetes Administrator (CKA)", Level: "Hands-on",
				Why: "Operating the cluster itself: install, network, storage and troubleshooting."},
			{Name: "Certified Kubernetes Security Specialist (CKS)", Level: "Hands-on",
				Why: "Hardening clusters and workloads. It requires a current CKA."},
		},
	},
}

func (a *App) paths(w http.ResponseWriter, r *http.Request, c *Ctx) {
	certs, err := a.listCerts()
	if err != nil {
		a.serverError(w, err)
		return
	}
	have := map[string]string{}
	for _, ce := range certs {
		have[ce.Code] = ce.Slug
	}
	out := make([]Path, len(certPaths))
	for i, p := range certPaths {
		out[i] = p
		out[i].Steps = append([]PathStep(nil), p.Steps...)
		for j, s := range out[i].Steps {
			if s.Code != "" {
				out[i].Steps[j].Slug = have[s.Code]
			}
		}
	}
	c.render(w, 200, "paths.html", map[string]any{"Paths": out})
}
