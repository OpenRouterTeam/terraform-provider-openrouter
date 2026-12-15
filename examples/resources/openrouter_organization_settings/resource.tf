resource "openrouter_organization_settings" "my_organizationsettings" {
  api_key_tag_policy = {
    is_admin_defined_keys_only   = false
    is_tags_required_on_new_keys = true
    required_tag_keys = [
      "team",
    ]
  }
  is_filtered_model_catalog_enabled = true
}