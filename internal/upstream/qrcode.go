package upstream

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

const signDetailAPI = "https://mobilelearn.chaoxing.com/newsign/signDetail"

type qrCodePayload struct {
	AID  string
	Code string
	Enc  string
}

func parseQRCode(rawValue string) (qrCodePayload, error) {
	rawValue = strings.TrimSpace(rawValue)
	if rawValue == "" {
		return qrCodePayload{}, fault("INVALID_ARGUMENT", "qr_payload is empty")
	}
	if strings.HasPrefix(rawValue, "SIGNIN:") {
		content := strings.TrimPrefix(rawValue, "SIGNIN:")
		if index := strings.Index(content, "-"); index >= 0 {
			content = content[:index]
		}
		parameters := map[string]string{}
		for _, part := range strings.Split(content, "&") {
			name, value := part, ""
			if index := strings.Index(part, "="); index >= 0 {
				name, value = part[:index], part[index+1:]
			}
			name, value = strings.TrimSpace(name), strings.TrimSpace(value)
			if name == "" || value == "" {
				continue
			}
			parameters[strings.ToLower(name)] = value
		}
		enc := parameters["enc"]
		code := parameters["code"]
		if code == "" {
			code = parameters["c"]
		}
		if enc == "" && code == "" {
			return qrCodePayload{}, fault("INVALID_ARGUMENT", "qr_payload has no enc or code parameter")
		}
		aidRaw := parameters["aid"]
		if aidRaw == "" {
			aidRaw = parameters["id"]
		}
		aid, err := qrActivityID(aidRaw)
		if err != nil {
			return qrCodePayload{}, err
		}
		return qrCodePayload{AID: aid, Code: code, Enc: enc}, nil
	}
	parsed, err := url.Parse(rawValue)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return qrCodePayload{}, fault("INVALID_ARGUMENT", "qr_payload is not a recognized QR code")
	}
	q := parsed.Query()
	enc := strings.TrimSpace(q.Get("enc"))
	if enc == "" {
		return qrCodePayload{}, fault("INVALID_ARGUMENT", "qr_payload has no enc parameter")
	}
	aid, err := qrActivityID(firstNonBlank(q.Get("id"), q.Get("aid")))
	if err != nil {
		return qrCodePayload{}, err
	}
	return qrCodePayload{AID: aid, Code: strings.TrimSpace(q.Get("c")), Enc: enc}, nil
}

func qrActivityID(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n <= 0 {
		return "", fault("INVALID_ARGUMENT", "QR activity id is invalid")
	}
	return strconv.FormatInt(n, 10), nil
}

func (c *Client) verifyQRCode(ctx context.Context, activityID string, payload qrCodePayload) error {
	if payload.AID != "" && payload.AID != activityID {
		return fault("INVALID_ARGUMENT", "QR activity does not match the selected activity")
	}
	if payload.Code == "" {
		return nil
	}
	aid := payload.AID
	if aid == "" {
		aid = activityID
	}
	b, err := c.get(ctx, signDetailAPI+"?"+orderedQuery("activePrimaryId", aid, "type", "1", "msg", payload.Code))
	if err != nil {
		return err
	}
	var detail struct {
		IsOver   int    `json:"isOver"`
		SignCode string `json:"signCode"`
	}
	if json.Unmarshal(b, &detail) != nil {
		return fault("UPSTREAM_SCHEMA", "QR sign detail not recognized")
	}
	if detail.IsOver == 1 || detail.SignCode != payload.Code {
		return fault("SIGN_QR_EXPIRED", "QR code is expired")
	}
	return nil
}
