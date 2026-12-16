package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// signedForm validates the wire contract shared by every modern sign variant
// and returns the raw form body plus decoded values. The request body is
// restored so handlers can also call FormValue.
func signedForm(t *testing.T, r *http.Request) (string, url.Values) {
	t.Helper()
	if r.Method != http.MethodPost {
		t.Fatalf("sign submission method = %s, want POST", r.Method)
	}
	if r.URL.RawQuery != "" {
		t.Fatalf("sign submission unexpectedly used query parameters: %s", r.URL.RawQuery)
	}
	if got := r.Header.Get("Content-Type"); got != signFormContentType {
		t.Fatalf("sign Content-Type = %q, want %q", got, signFormContentType)
	}
	if r.Header.Get("X-Requested-With") != "XMLHttpRequest" {
		t.Fatalf("X-Requested-With = %q", r.Header.Get("X-Requested-With"))
	}
	if r.Header.Get("Origin") != "https://mobilelearn.chaoxing.com" {
		t.Fatalf("Origin = %q", r.Header.Get("Origin"))
	}
	referer := r.Header.Get("Referer")
	if !strings.HasPrefix(referer, "https://mobilelearn.chaoxing.com/newsign/preSign?") {
		t.Fatalf("Referer = %q", referer)
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	values, err := url.ParseQuery(string(body))
	if err != nil {
		t.Fatalf("sign form body invalid: %v", err)
	}
	return string(body), values
}

func TestSignSubmissionRefererMatchesPreSignAndFormContract(t *testing.T) {
	var preSignQuerySeen, refererSeen string
	var c *Client
	c = academicClient(t, []Course{{ID: "course-1", ClassID: "class-1", Name: "Synthetic"}}, roundtrip(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v2/apis/active/student/activelist":
			return response(r, signActivityResponse(0, "")), nil
		case "/v2/apis/active/getPPTActiveInfo":
			return response(r, `{"result":1,"data":{"otherId":0,"ifphoto":0,"openCheckFaceFlag":0}}`), nil
		case "/newsign/preSign":
			preSignQuerySeen = r.URL.RawQuery
			return response(r, `<html>ready</html>`), nil
		case "/pptSign/stuSignajax":
			raw, q := signedForm(t, r)
			refererSeen = r.Header.Get("Referer")
			if q.Get("deviceCode") != c.device.DeviceCode {
				t.Fatal("device code missing")
			}
			if _, ok := q["validate"]; !ok || q.Get("validate") != "" {
				t.Fatalf("validate contract mismatch: %s", raw)
			}
			if !strings.HasPrefix(raw, "activeId=9001&courseId=course-1&uid=10001&clientip=&useragent=&latitude=-1&longitude=-1&appType=15&fid=20002&name=Synthetic+User&validate=&deviceCode=") {
				t.Fatalf("form order mismatch: %s", raw)
			}
			return response(r, "success"), nil
		case "/v2/apis/sign/getAttendInfo":
			return response(r, `{"result":1,"data":{"status":1}}`), nil
		default:
			t.Fatalf("unexpected request %s", r.URL.Path)
			return nil, nil
		}
	}))
	c.identity = &signIdentity{UID: "10001", PUID: "10001", FID: "20002", Name: "Synthetic User"}
	result, err := c.SignActivity(context.Background(), SignRequest{CourseID: "course-1", ClassID: "class-1", ActivityID: "9001"})
	if err != nil || !result.Verified || result.Method != "normal" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	wantQuery := "courseId=course-1&classId=class-1&activePrimaryId=9001&general=1&sys=1&ls=1&appType=15&uid=10001&isTeacherViewOpen=0"
	if preSignQuerySeen != wantQuery {
		t.Fatalf("preSign query=%q", preSignQuerySeen)
	}
	if refererSeen != "https://mobilelearn.chaoxing.com/newsign/preSign?"+wantQuery {
		t.Fatalf("sign Referer=%q", refererSeen)
	}
}

func TestAntiCheatEnvironmentRejectionIsTerminal(t *testing.T) {
	if _, err := signResponseState("  签到环境异常，请重新进入签到页\n"); SafeFault(err).Code != "SIGN_ENVIRONMENT_REJECTED" {
		t.Fatalf("direct classification: %v", err)
	}
	c := academicClient(t, []Course{{ID: "course-1", ClassID: "class-1", Name: "Synthetic"}}, roundtrip(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v2/apis/active/student/activelist":
			return response(r, signActivityResponse(4, "")), nil
		case "/v2/apis/active/getPPTActiveInfo":
			return response(r, `{"result":1,"data":{"otherId":4,"ifopenAddress":1,"locationLatitude":31,"locationLongitude":121,"locationRange":500}}`), nil
		case "/newsign/preSign":
			return response(r, `<html>ready</html>`), nil
		case "/pptSign/stuSignajax":
			signedForm(t, r)
			return response(r, "签到环境异常，请重新进入签到页"), nil
		default:
			t.Fatalf("unexpected request %s", r.URL.Path)
			return nil, nil
		}
	}))
	c.identity = &signIdentity{UID: "10001", FID: "20002", Name: "Synthetic User"}
	lat, lng := 31.0, 121.0
	_, err := c.SignActivity(context.Background(), SignRequest{
		CourseID: "course-1", ClassID: "class-1", ActivityID: "9001", Latitude: &lat, Longitude: &lng,
	})
	f := SafeFault(err)
	if f.Code != "SIGN_ENVIRONMENT_REJECTED" || f.Retryable || strings.Contains(f.Message, "签到") {
		t.Fatalf("fault=%+v", f)
	}
	encoded, _ := json.Marshal(safeResponseEvidence("/pptSign/stuSignajax", []byte("签到环境异常，请重新进入签到页")))
	if !strings.Contains(string(encoded), `"outcome":"SIGN_ENVIRONMENT_REJECTED"`) || strings.Contains(string(encoded), "签到") {
		t.Fatalf("evidence=%s", encoded)
	}
}

func TestFaceFailRetriesOnceWithConfirmedCode(t *testing.T) {
	for _, tc := range []struct {
		name       string
		alwaysFail bool
	}{
		{"retry succeeds", false},
		{"second failure stops", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := academicClient(t, []Course{{ID: "course-1", ClassID: "class-1", Name: "Synthetic"}}, roundtrip(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/v2/apis/active/student/activelist":
					return response(r, signActivityResponse(0, "")), nil
				case "/v2/apis/active/getPPTActiveInfo":
					return response(r, `{"result":1,"data":{"otherId":0,"ifphoto":0,"openCheckFaceFlag":1}}`), nil
				case "/newsign/preSign":
					return response(r, `<html>ready</html>`), nil
				case "/pptSign/check-face-result":
					return response(r, `{"status":1,"enc":"face-enc","code":"face-code"}`), nil
				case "/pptSign/stuSignajax":
					calls++
					_, q := signedForm(t, r)
					if q.Get("faceEnc") != "face-enc" || q.Get("faceCode") != "face-code" || q.Get("currentFaceId") != "face-object" || q.Get("ifCFP") != "0" || q.Get("validate") != "" {
						t.Fatalf("base face parameters changed: %v", q)
					}
					if calls == 1 {
						if q.Get("faceFailConfirmed") != "0" || q.Get("faceFailCode") != "" {
							t.Fatalf("first submission face fail params: %v", q)
						}
						return response(r, "faceFail_2"), nil
					}
					if q.Get("faceFailConfirmed") != "1" || q.Get("faceFailCode") != "2" {
						t.Fatalf("retry face fail params: %v", q)
					}
					if tc.alwaysFail {
						return response(r, "faceFail_2"), nil
					}
					return response(r, "success"), nil
				case "/v2/apis/sign/getAttendInfo":
					return response(r, `{"result":1,"data":{"status":1}}`), nil
				default:
					t.Fatalf("unexpected request %s", r.URL.Path)
					return nil, nil
				}
			}))
			c.identity = &signIdentity{UID: "10001", FID: "20002", Name: "Synthetic User", CXCID: "cx-cid", SC: "device-secret"}
			result, err := c.SignActivity(context.Background(), SignRequest{
				CourseID: "course-1", ClassID: "class-1", ActivityID: "9001", FaceObjectID: "face-object",
			})
			if tc.alwaysFail {
				if SafeFault(err).Code != "FACE_CHECK_REJECTED" || calls != 2 || result.Verified {
					t.Fatalf("result=%+v err=%v calls=%d", result, err, calls)
				}
				return
			}
			if err != nil || !result.Verified || calls != 2 {
				t.Fatalf("result=%+v err=%v calls=%d", result, err, calls)
			}
		})
	}
}

func TestBareValidateStoresEmptyEnc2AndRejectedResubmissionClearsChallenge(t *testing.T) {
	if state, err := signResponseState("validate"); state != "validate" || err != nil {
		t.Fatalf("bare validate state=%q err=%v", state, err)
	}
	signCalls := 0
	c := academicClient(t, []Course{{ID: "course-1", ClassID: "class-1", Name: "Synthetic"}}, roundtrip(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v2/apis/active/student/activelist":
			return response(r, signActivityResponse(5, "")), nil
		case "/v2/apis/active/getPPTActiveInfo":
			return response(r, `{"result":1,"data":{"otherId":5,"ifNeedVCode":0,"openCheckFaceFlag":0}}`), nil
		case "/newsign/preSign":
			return response(r, `<html>ready</html>`), nil
		case "/widget/sign/pcStuSignController/checkSignCode":
			return response(r, `{"result":1}`), nil
		case "/pptSign/stuSignajax":
			signCalls++
			_, q := signedForm(t, r)
			if _, ok := q["enc2"]; ok {
				t.Fatal("bare validate must not invent enc2")
			}
			return response(r, "validate"), nil
		default:
			t.Fatalf("unexpected request %s", r.URL.Path)
			return nil, nil
		}
	}))
	c.identity = &signIdentity{UID: "10001", FID: "20002", Name: "Synthetic User"}
	_, err := c.SignActivity(context.Background(), SignRequest{
		CourseID: "course-1", ClassID: "class-1", ActivityID: "9001", SignCode: "1234",
	})
	if SafeFault(err).Code != "CAPTCHA_REQUIRED" || signCalls != 1 {
		t.Fatalf("err=%v calls=%d", err, signCalls)
	}
	challenge, ok := c.captchaChallenges["9001"]
	if !ok || challenge.Enc2 != "" || challenge.Validate != "" {
		t.Fatalf("bare validate challenge=%+v ok=%t", challenge, ok)
	}

	rejectedCalls := 0
	c2 := academicClient(t, []Course{{ID: "course-1", ClassID: "class-1", Name: "Synthetic"}}, roundtrip(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v2/apis/active/student/activelist":
			return response(r, signActivityResponse(5, "")), nil
		case "/v2/apis/active/getPPTActiveInfo":
			return response(r, `{"result":1,"data":{"otherId":5,"ifNeedVCode":0,"openCheckFaceFlag":0}}`), nil
		case "/newsign/preSign":
			return response(r, `<html>ready</html>`), nil
		case "/widget/sign/pcStuSignController/checkSignCode":
			return response(r, `{"result":1}`), nil
		case "/pptSign/stuSignajax":
			rejectedCalls++
			_, q := signedForm(t, r)
			if q.Get("validate") != "rejected-token" || q.Get("enc2") != "old-enc2" {
				t.Fatalf("retry parameters not preserved: %v", q)
			}
			return response(r, "validate_new-enc2"), nil
		default:
			t.Fatalf("unexpected request %s", r.URL.Path)
			return nil, nil
		}
	}))
	c2.identity = &signIdentity{UID: "10001", FID: "20002", Name: "Synthetic User"}
	c2.captchaChallenges = map[string]signCaptchaChallenge{"9001": {
		ActivityID: "9001", CourseID: "course-1", ClassID: "class-1", Enc2: "old-enc2", Validate: "rejected-token", CreatedAt: time.Now().UTC(),
	}}
	_, err = c2.SignActivity(context.Background(), SignRequest{
		CourseID: "course-1", ClassID: "class-1", ActivityID: "9001", SignCode: "1234",
	})
	if SafeFault(err).Code != "SIGN_CAPTCHA_REJECTED" || rejectedCalls != 1 {
		t.Fatalf("err=%v calls=%d", err, rejectedCalls)
	}
	if _, exists := c2.captchaChallenges["9001"]; exists {
		t.Fatal("rejected captcha challenge was retained")
	}
}

func TestStaticQRSignOmitsEnc(t *testing.T) {
	c := academicClient(t, []Course{{ID: "course-1", ClassID: "class-1", Name: "Synthetic"}}, roundtrip(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v2/apis/active/student/activelist":
			return response(r, signActivityResponse(2, "")), nil
		case "/v2/apis/active/getPPTActiveInfo":
			return response(r, `{"result":1,"data":{"otherId":2,"ifopenAddress":0,"ifNeedVCode":0,"openCheckFaceFlag":0}}`), nil
		case "/newsign/preSign":
			return response(r, `<html>ready</html>`), nil
		case "/newsign/signDetail":
			if r.URL.RawQuery != "activePrimaryId=9001&type=1&msg=staticcode" {
				t.Fatal(r.URL.RawQuery)
			}
			return response(r, `{"isOver":0,"signCode":"staticcode"}`), nil
		case "/pptSign/stuSignajax":
			raw, q := signedForm(t, r)
			if _, ok := q["enc"]; ok {
				t.Fatalf("static QR submission included enc: %s", raw)
			}
			if q.Get("activeId") != "9001" || q.Get("courseId") != "course-1" || q.Get("validate") != "" {
				t.Fatalf("static QR parameters: %s", raw)
			}
			return response(r, "success"), nil
		case "/v2/apis/sign/getAttendInfo":
			return response(r, `{"result":1,"data":{"status":1}}`), nil
		default:
			t.Fatalf("unexpected request %s", r.URL.Path)
			return nil, nil
		}
	}))
	c.identity = &signIdentity{UID: "10001", PUID: "10001", FID: "20002", Name: "Synthetic User"}
	result, err := c.SignActivity(context.Background(), SignRequest{
		CourseID: "course-1", ClassID: "class-1", ActivityID: "9001", QRPayload: "SIGNIN:id=9001&code=staticcode",
	})
	if err != nil || !result.Verified || result.Method != "qrcode" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestFaceCheckRequiresStatusAndReferer(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		wantCode   string
	}{
		{"CFR002 environment rejection", `{"status":1,"code":"CFR002"}`, "FACE_CHECK_REJECTED"},
		{"missing status", `{"enc":"synthetic-enc","code":"ok"}`, "FACE_CHECK_REJECTED"},
		{"blank enc", `{"status":1,"enc":"","code":"ok"}`, "FACE_CHECK_REJECTED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var referer string
			c := academicClient(t, []Course{{ID: "course-1", ClassID: "class-1"}}, roundtrip(func(r *http.Request) (*http.Response, error) {
				referer = r.Header.Get("Referer")
				return response(r, tc.body), nil
			}))
			identity := signIdentity{UID: "10001", PUID: "10001", FID: "20002", Name: "Synthetic", CXCID: "cx-cid", SC: "device-secret"}
			_, _, err := c.faceCheck(context.Background(), Activity{ID: "9001", CourseID: "course-1", ClassID: "class-1"}, "face-object", identity)
			if SafeFault(err).Code != tc.wantCode {
				t.Fatalf("err=%v", err)
			}
			if !strings.HasPrefix(referer, "https://mobilelearn.chaoxing.com/newsign/preSign?courseId=course-1&classId=class-1&activePrimaryId=9001&") {
				t.Fatalf("referer=%q", referer)
			}
		})
	}
}
