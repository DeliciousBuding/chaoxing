package upstream

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"
)

func TestReadSignRelationPairsSignOutWithMainSignIn(t *testing.T) {
	c := academicClient(t, []Course{{ID: "course-1", ClassID: "class-1"}}, roundtrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v2/apis/active/getPPTActiveInfo" || r.URL.Query().Get("activeId") != "9002" {
			t.Fatalf("unexpected read %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		return response(r, `{"result":1,"data":{"otherId":4,"signInId":9001}}`), nil
	}))
	relation, err := c.ReadSignRelation(context.Background(), "course-1", "class-1", "9002")
	if err != nil {
		t.Fatal(err)
	}
	if relation.Role != SignRoleSignOut || relation.MainSignInID != "9001" || relation.SignOutID != "" || relation.SignOutPublishAt != nil {
		t.Fatalf("%+v", relation)
	}
}

func TestReadSignRelationReportsScheduledSignOut(t *testing.T) {
	publish := time.Now().Add(time.Hour).UTC().Truncate(time.Millisecond)
	for _, tc := range []struct {
		name      string
		body      string
		published string
		at        *time.Time
	}{
		{"published", `{"result":1,"data":{"otherId":4,"signOutId":9002,"signOutPublishTimeStamp":` + strconv.FormatInt(publish.UnixMilli(), 10) + `}}`, "9002", &publish},
		{"unpublished", `{"result":1,"data":{"otherId":4,"signOutPublishTimeStamp":` + strconv.FormatInt(publish.UnixMilli(), 10) + `}}`, "", &publish},
		{"no sign-out event", `{"result":1,"data":{"otherId":4,"signOutPublishTimeStamp":4999}}`, "", nil},
		{"negative sentinel", `{"result":1,"data":{"otherId":4,"signOutPublishTimeStamp":-1}}`, "", nil},
		{"absent", `{"result":1,"data":{"otherId":4}}`, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := academicClient(t, []Course{{ID: "course-1", ClassID: "class-1"}}, roundtrip(func(r *http.Request) (*http.Response, error) {
				return response(r, tc.body), nil
			}))
			relation, err := c.ReadSignRelation(context.Background(), "course-1", "class-1", "9001")
			if err != nil {
				t.Fatal(err)
			}
			if relation.Role != SignRoleSignIn || relation.MainSignInID != "" || relation.SignOutID != tc.published {
				t.Fatalf("%+v", relation)
			}
			switch {
			case tc.at == nil && relation.SignOutPublishAt != nil:
				t.Fatalf("unexpected publish time %v", relation.SignOutPublishAt)
			case tc.at != nil && (relation.SignOutPublishAt == nil || !relation.SignOutPublishAt.Equal(*tc.at)):
				t.Fatalf("publish time %v", relation.SignOutPublishAt)
			}
		})
	}
}

func TestReadSignRelationRejectsClassOutsideAccount(t *testing.T) {
	calls := 0
	c := academicClient(t, []Course{{ID: "course-1", ClassID: "class-1"}}, roundtrip(func(r *http.Request) (*http.Response, error) {
		calls++
		return response(r, `{"result":1,"data":{"otherId":4,"signInId":9001}}`), nil
	}))
	if _, err := c.ReadSignRelation(context.Background(), "course-1", "class-2", "9002"); SafeFault(err).Code != "NOT_FOUND" || calls != 0 {
		t.Fatalf("foreign class read: calls=%d err=%v", calls, err)
	}
	if _, err := c.ReadSignRelation(context.Background(), "course-1", "class-1", ""); SafeFault(err).Code != "INVALID_ARGUMENT" || calls != 0 {
		t.Fatalf("missing activity: calls=%d err=%v", calls, err)
	}
}
