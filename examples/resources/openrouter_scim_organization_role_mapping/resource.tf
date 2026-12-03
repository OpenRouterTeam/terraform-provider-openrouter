data "openrouter_scim_groups" "admins" {
  display_name = "Admins"
}

resource "openrouter_scim_organization_role_mapping" "admins" {
  scim_group_id = data.openrouter_scim_groups.admins.data[0].id
  role          = "admin"
}
