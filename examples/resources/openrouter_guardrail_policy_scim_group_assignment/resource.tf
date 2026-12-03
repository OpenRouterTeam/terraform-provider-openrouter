resource "openrouter_guardrail_policy_scim_group_assignment" "engineering" {
  mapping_id         = openrouter_scim_group_mapping.engineering.id
  budget             = openrouter_guardrail_policy_budget.engineering.id
  model_availability = openrouter_guardrail_policy_model_availability.engineering.id
  moderation         = openrouter_guardrail_policy_moderation.engineering.id
}
