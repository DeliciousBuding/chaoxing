package upstream

import (
	"context"
	"net/http"
	"strconv"
	"strings"
)

const signFormContentType = "application/x-www-form-urlencoded; charset=UTF-8"

func (c *Client) signNormal(ctx context.Context, activity Activity, req SignRequest, identity signIdentity) (string, error) {
	pairs := []string{"activeId", activity.ID, "courseId", activity.CourseID, "uid", identity.signUID(), "clientip", "", "useragent", "", "latitude", "-1", "longitude", "-1", "appType", "15", "fid", identity.FID}
	if req.PhotoObjectID != "" {
		pairs = append(pairs, "objectId", req.PhotoObjectID)
	}
	pairs = append(pairs, "name", identity.Name, "validate", req.CaptchaValidate)
	pairs = append(pairs, "deviceCode", c.device.DeviceCode)
	if req.SignEnc2 != "" {
		pairs = append(pairs, "enc2", req.SignEnc2)
	}
	pairs = appendFaceParameters(pairs, req)
	return c.submitSign(ctx, activity, identity, pairs)
}

// submitSign mirrors the reference postSignForm flow: the ordered parameters
// move into a form POST with the pre-sign Referer, XMLHttpRequest and Origin
// headers. A faceFail_<code> response is resent once with faceFailCode and
// faceFailConfirmed=1 before surfacing any rejection.
func (c *Client) submitSign(ctx context.Context, activity Activity, identity signIdentity, pairs []string) (string, error) {
	headers := http.Header{
		"X-Requested-With": {"XMLHttpRequest"},
		"Origin":           {"https://mobilelearn.chaoxing.com"},
		"Referer":          {originPreSignURL(activity, identity.signUID())},
	}
	body, err := c.postSignForm(ctx, pairs, headers)
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(string(body))
	if strings.HasPrefix(text, "faceFail_") {
		if formHasKey(pairs, "faceFailCode") {
			return "", faceFailFault(text)
		}
		code := strings.TrimPrefix(text, "faceFail_")
		if _, err := strconv.Atoi(code); err != nil {
			return "", faceFailFault(text)
		}
		retryPairs := make([]string, 0, len(pairs)+4)
		for i := 0; i+1 < len(pairs); i += 2 {
			if pairs[i] == "faceFailCode" || pairs[i] == "faceFailConfirmed" {
				continue
			}
			retryPairs = append(retryPairs, pairs[i], pairs[i+1])
		}
		retryPairs = append(retryPairs, "faceFailCode", code, "faceFailConfirmed", "1")
		body, err = c.postSignForm(ctx, retryPairs, headers)
		if err != nil {
			return "", err
		}
		text = strings.TrimSpace(string(body))
		if strings.HasPrefix(text, "faceFail_") {
			return "", faceFailFault(text)
		}
	}
	return signResponseState(text)
}

func (c *Client) postSignForm(ctx context.Context, pairs []string, headers http.Header) ([]byte, error) {
	body, _, err := c.rawLimitWith(ctx, http.MethodPost, stuSignAPI, strings.NewReader(orderedQuery(pairs...)), signFormContentType, headers, maxRawResponseBytes)
	return body, err
}

func formHasKey(pairs []string, key string) bool {
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i] == key {
			return true
		}
	}
	return false
}

func faceFailFault(text string) error {
	code := strings.TrimPrefix(text, "faceFail_")
	if code == "2" {
		return fault("FACE_CHECK_REJECTED", "face liveness check failed")
	}
	return fault("FACE_CHECK_REJECTED", "face verification was not accepted")
}

func appendFaceParameters(pairs []string, req SignRequest) []string {
	if req.FaceEnc != "" && req.FaceObjectID != "" {
		pairs = append(pairs, "currentFaceId", req.FaceObjectID, "ifCFP", "0", "faceEnc", req.FaceEnc)
		if strings.TrimSpace(req.FaceCode) != "" {
			pairs = append(pairs, "faceCode", req.FaceCode)
		}
		pairs = append(pairs, "faceFailConfirmed", "0")
	}
	return pairs
}
