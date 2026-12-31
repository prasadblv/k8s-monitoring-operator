# Stakeholder Map

## Key Stakeholders and Their Interests

| Stakeholder | Interests | Authority | Communication Requirement | Source |
|-------------|-----------|-----------|---------------------------|--------|
| SRE teams | Cluster health, incident response, alerting | Technical decision-maker | Status reports every 3 days | [Q5], [Q7] |
| Platform engineers | Multi-tenant isolation, resource efficiency | Technical influencer | Dashboard access | [Q5] |
| Development teams | Easy debugging, deployment visibility | Influencer | Dashboard access | [Q5] |
| FinOps teams | Cost visibility, optimization | Influencer | Monthly FinOps cost reports | [Q5], [Q7] |
| Product teams | Feature delivery timeline | Decision-maker | Weekly status reports | [Q5], [Q7] |
| Data engineering teams | Scalable data pipelines | Influencer | Big data pipeline health reports | [Q5], [Q7] |
| Tech Lead | Technical scope decisions | Primary decision-maker | Direct communication | [Q6] |
| Product Manager | Feature prioritization based on market analysis | Secondary decision-maker | Status reports | [Q6] |

## Decision-Makers vs. Influencers

**Decision-Makers:**
- Tech Lead: Makes final technical scope decisions [Q6]
- Product Manager: Prioritizes features based on market analysis [Q6]

**Influencers:**
- SRE teams: Influence cluster health and monitoring requirements [Q5]
- Platform engineers: Influence multi-tenant isolation requirements [Q5]
- Development teams: Influence debugging and deployment visibility needs [Q5]
- FinOps teams: Influence cost tracking and optimization features [Q5]
- Data engineering teams: Influence data pipeline requirements [Q5]

## Communication Requirements

| Requirement | Cadence | Audience | Source |
|-------------|---------|----------|--------|
| Status reports | Every 3 days | All stakeholders | [Q7] |
| Weekly status reports | Weekly | Product teams | [Q7] |
| Monthly FinOps cost reports | Monthly | FinOps teams | [Q7] |
| Big data pipeline health reports | Ongoing | Data engineering teams | [Q7] |

## Assumptions & Open Questions
None.