# Market Research Questions

## Sources
- [desc] Initial description: "Generate a PRD for creating a production-ready, multi-tenant, secure, robust, observable and seamlessly upgradable Kubernetes monitoring operator for open operator-sdk. Update the PRD to support Grafana based monitoring stack. Also support opentelemetry with support for larger data collection. Support finops for the kubernetes cluster. Update the PRD to support big data and high processing environments. Analyze how AI agents can be leveraged with this project. Support for AI based workload should also be present. Provide AI agents for performace analysis across language stacks like java, python, go , rust. ebpf based profiling along with opentelemetry integration should be supported. Provide agents to analyze container images for vulnerabilities. A agentic based gated workflow(supporting vulnerability analysis) should be provided for allowing containers to be deployed in this cluster. All these features should be handled in a unified dashboard along with commandline(support for llm based chatbot).Plan for a RAG based pipeline to support further analysis of collected data. This should support large scale analysis. Add a extensible security framework for all k8s operations to make sure that attack surface for k8s cluster is minimal. This cluster can be tested using cyber security intelligence tool. Along with that support monitoring and securing cni, csi and other tools used by k8s cluster."
- [scope] Workflow-selected scope: `feature`.
- [Q1] Business problem: "Monitoring and securing muti-cluster kubernetes using opentelemetry and other best practices across organizations" (X)
- [Q2] Customer: "SRE teams maintaining Internal Developer Platforms(Muti cluster) in an organization" (X)
- [Q3] Success metrics: "All of the above along with high visibility into security incidents(with detailed reports) across muti-clusters in an organization" (X)
- [Q4] Trigger: "Market demand for a secure, observable and multi-tenant kubernetes cluster for Internal Developer Platforms" (X)
- [Q5] Stakeholders: "SRE teams maintaining Internal development platforms in an organization" (X)
- [Q6] Decision makers: "Tech Lead makes decision on technical aspects only product manager prioritizes feature based on market analysis" (X)
- [Q7] Communication: "Status reports for every 3 days should be suffficient" (X)
- [Q8] Exclusions: "Exclude advanced finops dashbord for v1. Support all other options" (X)
- [Q9] Big data: "Support options A to E" (X)
- [Q10] AI agents: "AI agent integraton planned from the start with security baked in from the beginning" (X)
- [Q11] AI workload: "Support A to G" (X)
- [Q12] Container security: "All of the above" (X)
- [Q13] Dashboard/CLI: "Option E" (X)
- [Q14] Security framework: "Option G" (X)
- [Q15] Infrastructure security: "Option E" (X)

## Q1: What competing products or solutions exist in the market for Kubernetes monitoring operators?
- A. Prometheus Operator / kube-prometheus-stack
- B. Grafana Agent / Grafana Cloud
- C. Datadog Kubernetes monitoring
- D. New Relic Kubernetes integration
- E. Elastic Observability for Kubernetes
- F. Splunk Observability Cloud
- G. OpenTelemetry Operator
- H. Thanos / Cortex for long-term storage
- X. Other (please specify)


## Q2: What are their strengths, weaknesses, and pricing models?
- A. Prometheus Operator: Open-source, strong ecosystem, but requires manual scaling and no built-in multi-tenancy
- B. Grafana Cloud: Managed service, excellent visualization, but vendor lock-in and costs scale with data
- C. Datadog: Comprehensive, auto-discovery, but expensive at scale
- D. New Relic: Full-stack observability, but complex pricing
- E. Elastic: Powerful search/analytics, but resource-intensive
- F. Splunk: Enterprise-grade, but very expensive
- G. OpenTelemetry Operator: Vendor-neutral, growing ecosystem, but still maturing
- H. Thanos/Cortex: Excellent long-term storage, but complex to operate
- X. Other (please specify)


## Q3: What industry trends or regulatory shifts are relevant?
- A. OpenTelemetry adoption as vendor-neutral standard
- B. eBPF-based observability gaining traction
- C. Multi-cluster / fleet management becoming standard
- D. FinOps / cloud cost optimization focus
- E. Security-first observability (DevSecOps)
- F. AI/ML for anomaly detection and root cause analysis
- G. Open-source vs SaaS preference shift
- X. Other (please specify)


## Q4: What do customers expect as table-stakes vs. differentiators?
- A. Table-stakes: Prometheus metrics, Grafana dashboards, alerting
- B. Table-stakes: Multi-cluster visibility, RBAC/SSO
- C. Differentiator: eBPF kernel-level visibility
- C. Differentiator: AI-powered root cause analysis
- D. Differentiator: Agentic workflows for automated remediation
- D. Differentiator: Unified security + observability platform
- E. Differentiator: RAG-based analysis of telemetry data
- X. Other (please specify)


## Q5: What is the build-vs-buy-vs-partner calculus for this operator?
- A. Build: Full control, custom integration, but high maintenance burden
- B. Buy: Faster time-to-market, vendor support, but vendor lock-in and cost
- C. Partner: Co-development with cloud provider, shared roadmap
- D. Hybrid: Build core operator, partner for AI/ML components
- X. Other (please specify)



## Q6: What market size or addressable audience are we targeting?
- A. Enterprise Kubernetes users (1000+ clusters)
- B. Mid-market (100-1000 clusters)
- C. Platform engineering teams building IDPs
- D. Managed service providers
- E. Open-source community adoption
- X. Other (please specify)


## Q7: What is the build-vs-buy-vs-partner assessment for AI components?
- A. Build AI agents in-house (RAG, anomaly detection)
- B. Buy/partner with AI platform (e.g., OpenAI, Anthropic, or specialized)
- C. Use open-source LLMs with fine-tuning
- D. Hybrid: Build orchestration, partner for model inference
- X. Other (please specify)


## Q8: What is the competitive positioning for extensible security framework?
- A. Differentiator: Built-in security vs bolt-on
- B. CNI/CSI monitoring as unique capability
- C. Cyber security intelligence tool integration
- D. Minimal attack surface as compliance enabler
- X. Other (please specify)


## Summary Confirmation
[Answer]:
