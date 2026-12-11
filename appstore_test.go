package client

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
)

const refusedBody = `{"ok":false,"checks":[{"id":"name","ok":true,"says":"\"weather\" is a name an app can hold"},{"id":"name-held","ok":false,"says":"the name \"weather\" is held by another app"}],"error":"the name \"weather\" is held by another app"}`

func TestAppStoreRefusal_IsTheReportCoreRefusedWith(t *testing.T) {
	for _, status := range []int{http.StatusConflict, http.StatusUnprocessableEntity} {
		err := fmt.Errorf("install: %w", &APIError{Method: "POST", Path: "/api/app-store/apps", StatusCode: status, Body: refusedBody})
		report := AppStoreRefusal(err)
		if report == nil || report.OK || len(report.Checks) != 2 || report.Checks[1].ID != "name-held" || report.Checks[1].OK ||
			report.Refusal != `the name "weather" is held by another app` {
			t.Fatalf("%d: the refusal is %+v", status, report)
		}
	}
}

func TestAppStoreRefusal_IsNothingForAnyOtherError(t *testing.T) {
	for why, err := range map[string]error{
		"no error":                   nil,
		"an error that is no answer": errors.New("dial tcp: connection refused"),
		"another status":             &APIError{StatusCode: http.StatusInternalServerError, Body: refusedBody},
		"a conflict in plain text":   &APIError{StatusCode: http.StatusConflict, Body: "port 9301 is already in use"},
		"a conflict with no checks":  &APIError{StatusCode: http.StatusConflict, Body: `{"error":"not the leader"}`},
	} {
		if report := AppStoreRefusal(err); report != nil {
			t.Errorf("%s: taken for a refusal: %+v", why, report)
		}
	}
}
