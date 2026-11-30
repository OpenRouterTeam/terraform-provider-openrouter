package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/OpenRouterTeam/terraform-provider-openrouter/internal/sdk/models/shared"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// guardrailPolicyAssignmentTypes are the policy types the assignment route
// accepts. The list is the request enum, not the set of routed policy families:
// `rate_limit` is accepted here even though no rate-limit policy family has a
// route of its own, and a config that names it validates and then fails at the
// API if no such policy exists.
var guardrailPolicyAssignmentTypes = []string{
	"budget",
	"model_availability",
	"moderation",
	"rate_limit",
}

func guardrailPolicyAssignmentTypeValidator() validator.String {
	return stringvalidator.OneOf(guardrailPolicyAssignmentTypes...)
}

// maxGuardrailPolicyAssignmentAttempts bounds the compare-and-swap retries. Each
// attempt is one write preceded by a fresh read, so the first write plus one
// retry absorbs the ordinary case: something else moved this subject's assignment
// for this policy type between the read and the write.
//
// The racing writer is not a sibling resource. This route sets the assignment for
// a policy type rather than adding to it — verified live: assigning a second
// policy of one type to a subject that already held one left only the second —
// so one subject holds one policy per type. Two resources of this family
// declaring the same subject and policy type displace each other rather than
// conflict: each write carries the state it read immediately before it, so the
// compare-and-swap succeeds and the retry is not what reconciles them. A
// conflict that outlives the retry means another apply, the dashboard or another
// API client is writing continuously, which is worth reporting rather than
// retrying through.
const maxGuardrailPolicyAssignmentAttempts = 2

// guardrailPolicyAssignment identifies one policy's assignment to one subject.
type guardrailPolicyAssignment struct {
	// SubjectID is an API key hash or an organization member user ID.
	SubjectID string
	// PolicyType is one of guardrailPolicyAssignmentTypes.
	PolicyType string
	// PolicyID is the policy being assigned or removed.
	PolicyID string
}

// guardrailPolicyAssignmentRead is the answer to one assignment read.
type guardrailPolicyAssignmentRead struct {
	// State is the stored assignment state, nil when the subject is gone.
	State *shared.GuardrailPolicyAssignmentState
	// NotFound reports that the subject is gone, which the route answers with a
	// 400 naming the subject rather than with a 404: a subject holding no
	// policies of a type still answers 200 with empty lists, which the live route
	// was observed doing for all four types. A read 404 is not an absence signal
	// here and is reported as an error instead, because these routes also answer
	// 404 for reasons that leave the assignment in place.
	NotFound bool
}

// guardrailPolicyAssignmentChange is what one write answered.
//
// The route answers one status per case rather than one shape, so a single field
// cannot carry the result. A 409 means the state moved under the write and is
// settled by reading again. A 400 naming the subject on a removal, and a 404
// naming the policy as absent from the workspace, already establish the wanted
// end state and need no read. A 200 carries its own answer in `data`, which the
// response schema requires, so it is read rather than assumed.
type guardrailPolicyAssignmentChange struct {
	// Conflict is a 409, whose meaning the caller settles by reading again.
	Conflict bool
	// ConflictMessage is the API's own explanation of a 409, quoted by the
	// failure that ends a run of them.
	ConflictMessage string
	// Changed is the 200 body's `data`.
	Changed bool
	// Confirmed marks a status that already establishes the wanted end state
	// without a 200.
	Confirmed bool
}

// guardrailPolicyAssignmentAPI is the pair of SDK calls one subject kind needs.
// The two subject kinds are different routes with their subject in a different
// field, so the shared read-modify-write below is written against these two
// functions rather than against an interface carrying every parameter.
type guardrailPolicyAssignmentAPI struct {
	// subjectPath names the configuration attribute holding the subject, so an
	// error caused by the key or the member is reported against that attribute
	// rather than against the resource as a whole. The sibling hand-written
	// assignments report a subject failure the same way.
	subjectPath path.Path
	read        func(ctx context.Context, a guardrailPolicyAssignment, workspaceID string) (guardrailPolicyAssignmentRead, diag.Diagnostics)
	// change assigns or removes one policy and reports what the write answered.
	// A 409 covers both a stale expected_assignment and a removal of a policy the
	// subject does not hold, so it is never interpreted; the message is carried
	// for the report a failure ends with.
	change func(ctx context.Context, a guardrailPolicyAssignment, workspaceID string, assigned bool, expected shared.GuardrailPolicyAssignmentState) (guardrailPolicyAssignmentChange, diag.Diagnostics)
}

// assignmentHolds reports whether the subject holds the policy directly.
//
// The inherited list is deliberately ignored. A policy the subject receives
// from the workspace default is not an assignment, cannot be removed by this
// route, and is not something this resource manages: comparing against it would
// make an inherited policy read as an assignment Terraform does not own.
func assignmentHolds(state shared.GuardrailPolicyAssignmentState, policyID string) bool {
	for _, id := range state.PolicyIds {
		if id == policyID {
			return true
		}
	}
	return false
}

// reconcileGuardrailPolicyAssignment makes the stored assignment match want.
//
// The route is a compare-and-swap: a write must carry the state the caller last
// read, and a state that moved answers 409. That status is also the answer to
// removing a policy the subject does not hold, so the two conflicts cannot be
// told apart by status code. They are therefore not interpreted. Every write is
// preceded by a read that decides whether a write is needed at all, and a 409
// is resolved by reading again rather than by being treated as success or as
// fatal: reading first is what makes a destroy of an already-removed assignment
// a no-op instead of a failed apply.
func reconcileGuardrailPolicyAssignment(ctx context.Context, api guardrailPolicyAssignmentAPI, a guardrailPolicyAssignment, workspaceID string, want bool) diag.Diagnostics {
	var diags diag.Diagnostics

	for attempt := 0; ; attempt++ {
		got, readDiags := api.read(ctx, a, workspaceID)
		diags.Append(readDiags...)
		if diags.HasError() {
			return diags
		}

		if got.NotFound {
			if !want {
				// The subject or the scope went away, so nothing is left to
				// remove and the destroy completes.
				return diags
			}
			diags.AddAttributeError(
				api.subjectPath,
				"subject not found",
				fmt.Sprintf("The API does not know this subject in this workspace, so policy %q could not be assigned and nothing was assigned. The API key or the member may have been deleted, or the workspace scope may not be the one that holds it.", a.PolicyID),
			)
			return diags
		}

		if assignmentHolds(*got.State, a.PolicyID) == want {
			// Already in the wanted state, either because nothing changed since
			// the last apply or because a re-read after a conflict found it so.
			return diags
		}

		outcome, changeDiags := api.change(ctx, a, workspaceID, want, *got.State)
		diags.Append(changeDiags...)
		if diags.HasError() {
			return diags
		}
		if !outcome.Conflict {
			if !outcome.Changed && !outcome.Confirmed {
				// The API answered 200 and reported the assignment did not
				// change. Neither success nor failure is read into that: the
				// read in front of this write is what makes a no-change answer
				// possible, so the state on the server settles it.
				return guardrailPolicyAssignmentConfirmChange(ctx, api, a, workspaceID, want, diags)
			}
			return diags
		}
		if attempt+1 >= maxGuardrailPolicyAssignmentAttempts {
			detail := "The API returned no explanation."
			if outcome.ConflictMessage != "" {
				detail = fmt.Sprintf("The API said: %s.", outcome.ConflictMessage)
			}
			diags.AddError(
				fmt.Sprintf("assignments changed while %s policy %q", assignmentVerb(want), a.PolicyID),
				fmt.Sprintf("The API answered 409 for the state read immediately before the write, %d times, so this apply never observed a stable state to write against. The route also answers 409 for a removal that was never an assignment; the read in front of each write rules that case out for the state it observed, but a writer that removed the membership after that read produces the same status, so the API's own words are reported alongside this message rather than interpreted. %s Re-run once whatever else is writing this assignment stops.", maxGuardrailPolicyAssignmentAttempts, detail),
			)
			return diags
		}
	}
}

// guardrailPolicyAssignmentConfirmChange settles a 200 whose body reported that
// the assignment did not change.
//
// That answer is not read as success, because the write was issued against a
// read that showed the subject in the other state, and it is not read as failure
// either, because the API is entitled to report a write that it stored without
// the assignment moving (a removal of a policy another writer had already
// removed, for one). One read of the state settles it, and only this answer pays
// for that read: the ordinary answer is `data: true`.
func guardrailPolicyAssignmentConfirmChange(ctx context.Context, api guardrailPolicyAssignmentAPI, a guardrailPolicyAssignment, workspaceID string, want bool, diags diag.Diagnostics) diag.Diagnostics {
	got, readDiags := api.read(ctx, a, workspaceID)
	diags.Append(readDiags...)
	if diags.HasError() {
		return diags
	}

	if got.NotFound {
		if !want {
			// The subject went away, so there is nothing left to remove.
			return diags
		}
		diags.AddAttributeError(
			api.subjectPath,
			"subject not found",
			fmt.Sprintf("The API answered the request to assign policy %q without recording a change, and does not know this subject in this workspace. Nothing was assigned. The API key or the member may have been deleted, or the workspace scope may not be the one that holds it.", a.PolicyID),
		)
		return diags
	}

	if assignmentHolds(*got.State, a.PolicyID) == want {
		return diags
	}

	state := "still does not hold it"
	if !want {
		state = "still holds it"
	}
	diags.AddAttributeError(
		api.subjectPath,
		"assignment did not change",
		fmt.Sprintf("The API accepted the request to %s policy %q, answered that the assignment did not change, and reading the state back shows the subject %s. Nothing is assumed either way: the assignment is in the state this message reports, so a re-run decides from a fresh read.", assignmentVerb(want), a.PolicyID, state),
	)
	return diags
}

// guardrailPolicyAssignmentRemovalAlreadyDone reports whether a write that
// answered 400 is the removal the pre-read confirmed rather than a failure. A
// subject can go away between the pre-read and the write, and the same 400 on
// an assign stays an error because nothing was assigned.
func guardrailPolicyAssignmentRemovalAlreadyDone(statusCode int, assigned bool, badRequest *shared.BadRequestResponse) bool {
	return statusCode == 400 && !assigned && guardrailPolicyAssignmentSubjectGone(badRequest)
}

func assignmentVerb(assigned bool) string {
	if assigned {
		return "assigning"
	}
	return "removing"
}

// guardrailPolicyAssignmentSubjectGone reports whether a 400 from this route means
// the subject no longer exists rather than that the request was malformed.
//
// Measured against the live route, because the status alone does not say: a
// deleted API key answers 400 "One or more API keys were not found", a member who
// is not in the workspace answers 400 "The policy assignment subject is
// unavailable in this workspace", and a malformed request (a missing scope, an
// unknown policy type) answers 400 "Invalid guardrail policy request". Only the
// two subject messages are drift; the rest is an error the caller has to see.
//
// The route reports these cases in prose rather than in distinct codes, so a
// rewording upstream stops matching. That direction fails safe: the case falls
// back to an error rather than to a resource silently dropped from state.
func guardrailPolicyAssignmentSubjectGone(badRequest *shared.BadRequestResponse) bool {
	if badRequest == nil || badRequest.Error.Message == "" {
		return false
	}
	message := badRequest.Error.Message
	return strings.Contains(message, "API keys were not found") ||
		strings.Contains(message, "subject is unavailable in this workspace")
}

// guardrailPolicyAssignmentPolicyAbsent reports whether a 404 body names the
// policy as absent from the workspace. That is the only 404 measured on these
// routes, and the only one that establishes anything: every route answers 404
// for an organization without the guardrails backend, where nothing about the
// assignment is known either way, so a caller that read the status alone would
// mistake an unavailable route for a finished removal. The comparison is exact
// against the measured message, because a removal that completes on a merely
// similar sentence would write off an assignment that is still there: a
// reworded or padded message fails closed and asks for a re-run instead.
func guardrailPolicyAssignmentPolicyAbsent(body *shared.NotFoundResponse) bool {
	if body == nil {
		return false
	}
	return body.Error.Message == "Policy not found in this workspace"
}

// guardrailPolicyAssignmentConflictMessage reads the API's explanation from a
// 409 body, so a failure caused by continuous concurrent writes quotes the
// route rather than only this provider's account of it.
func guardrailPolicyAssignmentConflictMessage(res *shared.ConflictResponse) string {
	if res != nil && res.Error.Message != "" {
		return res.Error.Message
	}
	return ""
}

// guardrailPolicyAssignmentID renders the identifier this resource stores: the
// subject, the policy type and the policy, which together are the assignment.
//
// The workspace is deliberately not part of it, even though the read needs one.
// The workspace is an attribute with a value of its own, and an identifier that
// changed shape depending on whether a workspace had been resolved would make
// two forms of the same assignment look like two assignments. An organization
// management key importing this identifier adds the workspace prefix; the
// missing scope is answered with 400 rather than by reading the wrong
// workspace, which is what the error message says.
func guardrailPolicyAssignmentID(a guardrailPolicyAssignment) string {
	return strings.Join([]string{a.SubjectID, a.PolicyType, a.PolicyID}, "/")
}

// parseGuardrailPolicyAssignmentID splits an import identifier, which is
// <subject>/<policy_type>/<policy_id> for a workspace-scoped key and
// <workspace_id>/<subject>/<policy_type>/<policy_id> for an organization
// management key. The subject kind is not part of the identifier because the
// resource type already decides it.
func parseGuardrailPolicyAssignmentID(id string) (workspaceID string, a guardrailPolicyAssignment, err error) {
	format := "expected an import ID in the format <key hash or member ID>/<policy_type>/<policy_id>, or <workspace_id>/<key hash or member ID>/<policy_type>/<policy_id>"

	parts := strings.Split(id, "/")
	switch len(parts) {
	case 3:
		// A workspace-scoped key's own workspace is the scope, so its
		// identifier carries none and the read omits the parameter.
	case 4:
		if parts[0] == "" {
			return "", a, fmt.Errorf("%s, got %q", format, id)
		}
		workspaceID, parts = parts[0], parts[1:]
	default:
		return "", a, fmt.Errorf("%s, got %q", format, id)
	}

	// The workspace is checked in its own branch above: an absent one is the
	// documented form for a workspace-scoped key, so it cannot be empty-checked
	// alongside the three parts that must always be present.
	for _, part := range parts {
		if part == "" {
			return "", a, fmt.Errorf("%s, got %q", format, id)
		}
	}

	a = guardrailPolicyAssignment{SubjectID: parts[0], PolicyType: parts[1], PolicyID: parts[2]}
	if !guardrailPolicyAssignmentTypeIsKnown(a.PolicyType) {
		return "", a, fmt.Errorf("policy_type %q is not one of %s", a.PolicyType, strings.Join(guardrailPolicyAssignmentTypes, ", "))
	}
	return workspaceID, a, nil
}

func guardrailPolicyAssignmentTypeIsKnown(policyType string) bool {
	for _, known := range guardrailPolicyAssignmentTypes {
		if known == policyType {
			return true
		}
	}
	return false
}

// guardrailPolicyAssignmentOptionalString renders an absent workspace as the
// omitted parameter the route documents for a workspace-scoped key, whose own
// workspace the API applies by default.
func guardrailPolicyAssignmentOptionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
