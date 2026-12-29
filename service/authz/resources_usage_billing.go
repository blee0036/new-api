package authz

const ResourceUsageBilling = "usage_billing"

// UsageBillingRead reads every user's monthly spend together with their email
// address, so only root holds it until root grants it to an administrator.
var UsageBillingRead = Permission{Resource: ResourceUsageBilling, Action: ActionRead}

func init() {
	RegisterResource(ResourceDefinition{
		Resource: ResourceUsageBilling,
		LabelKey: "Monthly Billing",
		Actions: []ActionDefinition{{
			Action:         ActionRead,
			LabelKey:       "View monthly user billing",
			DescriptionKey: "View each user's daily spend for a calendar month, including email addresses.",
		}},
	})
}
