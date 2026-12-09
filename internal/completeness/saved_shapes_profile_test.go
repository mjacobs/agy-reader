package completeness

import (
	"strings"
	"testing"
)

// The profile changes once for the two shapes of agy-reader#5rmg and
// agy-reader#1xmt, so a conversation held for either shape is checked again.
// An attestation minted under the previous profile does not cover them.
func TestSavedShapesInvalidatePreviousProfile(t *testing.T) {
	previous := strings.SplitN(Profile, "-savedshapes5rmg1xmt", 2)[0]
	if previous == Profile || !strings.Contains(Profile, "-desktopyakm-savedshapes5rmg1xmt") {
		t.Fatal("profile does not append savedshapes5rmg1xmt")
	}
	editRaw := invalidEditPathTrajectory(t, nil)
	createRaw, createShown := createFeedback1526Pair(t)
	for name, pair := range map[string][2]string{
		"invalid edit_file":    {editRaw, editRaw},
		"feedback on a create": {createRaw, createShown},
	} {
		t.Run(name, func(t *testing.T) {
			s := snapshot1216(t, pair[0])
			a, r := s.VerifyResponses([]byte(pair[0]), []byte(pair[1]))
			if r.State != Verified {
				t.Fatal(r)
			}
			a.Profile = previous
			if r := s.CheckAttestation([]byte(pair[1]), a); r.State != Unknown {
				t.Fatalf("previous profile accepted: %+v", r)
			}
		})
	}
}
