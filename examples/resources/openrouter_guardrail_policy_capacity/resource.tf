resource "openrouter_guardrail_policy_capacity" "my_guardrailpolicycapacity" {
  api_key_hashes = [
    "c56454edb818d6b14bc0d61c46025f1450b0f4012d12304ab40aacb519fcbc93",
  ]
  config = {
    bucket_by = [
      "member",
      "model",
    ]
    limits = [
      {
        limit = 100000
        models = {
          array_of_str = [
            "openai/gpt-4o",
          ]
        }
        unit = "tokens"
      }
    ]
  }
  is_workspace_default = false
  member_ids = [
    "user_2abcDEFghiJKLmnoPQRstu",
  ]
  move_existing_assignments = true
  name                      = "Engineering monthly budget"
  opted_out_api_key_hashes = [
    "c56454edb818d6b14bc0d61c46025f1450b0f4012d12304ab40aacb519fcbc93",
  ]
  opted_out_member_ids = [
    "user_2abcDEFghiJKLmnoPQRstu",
  ]
  policy_type  = "rate_limit"
  workspace_id = "0df9e665-d932-5740-b2c7-b52af166bc11"
}