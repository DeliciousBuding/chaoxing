package upstream

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

const basePageURL = "https://i.chaoxing.com/base"

var (
	profileNameAriaPattern = regexp.MustCompile(`aria-label="账号：([^"<]{1,40})"`)
	profileNameTextPattern = regexp.MustCompile(`账号：([^<\s]{1,40})`)
	profileSchoolPattern   = regexp.MustCompile(`id="siteName"[^>]*title="([^"]+)"`)
	profileUIDPattern      = regexp.MustCompile(`var\s+uid\s*=\s*'?(\d+)'?`)
	profileFIDJSONPattern  = regexp.MustCompile(`"fid"\s*:\s*"?(\d+)"?`)
	profileFIDVarPattern   = regexp.MustCompile(`var\s+fid\s*=\s*'?(\d+)'?`)
)

type AccountProfile struct {
	Name       string    `json:"name"`
	School     string    `json:"school"`
	UID        string    `json:"uid"`
	FID        string    `json:"fid"`
	SchoolYear string    `json:"school_year,omitempty"`
	Semester   string    `json:"semester,omitempty"`
	FetchedAt  time.Time `json:"fetched_at"`
}

func parseProfileHTML(b []byte) (AccountProfile, error) {
	s := string(b)
	p := AccountProfile{FetchedAt: time.Now().UTC()}
	if m := profileNameAriaPattern.FindStringSubmatch(s); m != nil {
		p.Name = strings.TrimSpace(m[1])
	} else if m := profileNameTextPattern.FindStringSubmatch(s); m != nil {
		p.Name = strings.TrimSpace(m[1])
	}
	if m := profileSchoolPattern.FindStringSubmatch(s); m != nil {
		p.School = strings.TrimSpace(m[1])
	}
	if m := profileUIDPattern.FindStringSubmatch(s); m != nil {
		p.UID = strings.TrimSpace(m[1])
	}
	if m := profileFIDJSONPattern.FindStringSubmatch(s); m != nil {
		p.FID = strings.TrimSpace(m[1])
	} else if m := profileFIDVarPattern.FindStringSubmatch(s); m != nil {
		p.FID = strings.TrimSpace(m[1])
	}
	if p.Name == "" && p.School == "" && p.UID == "" && p.FID == "" {
		return AccountProfile{}, fault("UPSTREAM_SCHEMA", "profile page fields not recognized")
	}
	return p, nil
}

func (c *Client) profile(ctx context.Context) (any, error) {
	p := AccountProfile{FetchedAt: time.Now().UTC()}
	if b, err := c.get(ctx, basePageURL); err == nil {
		if parsed, parseErr := parseProfileHTML(b); parseErr == nil {
			p = parsed
		}
	}
	if p.Name == "" || p.UID == "" || p.FID == "" {
		if identity, err := c.fetchSignIdentity(ctx); err == nil {
			if p.Name == "" {
				p.Name = strings.TrimSpace(identity.Name)
			}
			if p.UID == "" {
				p.UID = strings.TrimSpace(identity.UID)
				if p.UID == "" {
					p.UID = strings.TrimSpace(identity.PUID)
				}
			}
			if p.FID == "" {
				p.FID = strings.TrimSpace(identity.FID)
			}
		}
	}
	if p.Name == "" && p.School == "" && p.UID == "" && p.FID == "" {
		return nil, fault("UPSTREAM_SCHEMA", "profile fields unavailable from base page and identity endpoint")
	}
	// Enrich semester metadata from cached schedule if available, or a single
	// lightweight current-week schedule read (best-effort; never fails profile).
	if c.semesterSchedule != nil && time.Since(c.semesterScheduleAt) < semesterScheduleTTL {
		p.SchoolYear = c.semesterSchedule.SchoolYear
		p.Semester = c.semesterSchedule.Semester
	} else if sb, err := c.authenticatedRead(ctx, "POST", scheduleLessonsURL, nil); err == nil {
		var raw map[string]any
		if json.Unmarshal(sb, &raw) == nil && raw["result"] == float64(1) {
			if meta, _, err := parseSchedulePage(sb); err == nil {
				p.SchoolYear = meta.SchoolYear
				p.Semester = meta.Semester
			}
		}
	}
	return map[string]any{
		"profile":    p,
		"complete":   true,
		"coverage":   "account_base_profile",
		"fetched_at": p.FetchedAt,
	}, nil
}
