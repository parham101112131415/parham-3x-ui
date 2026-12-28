package controller

import (
	"testing"

	"github.com/gin-gonic/gin"
)

// The plan/client-extra routes mix static segments (/plans, /testClients,
// /bulkRenew) with the existing /:email/... wildcards on the same group;
// registration must not panic and every route must be present.
func TestPlanAndClientExtraRoutesRegister(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	clients := router.Group("/panel/api/clients")
	NewClientController(clients)
	NewGroupController(clients)

	want := map[string]bool{
		"GET /panel/api/clients/plans":                  false,
		"POST /panel/api/clients/plans/create":          false,
		"POST /panel/api/clients/plans/update/:id":      false,
		"POST /panel/api/clients/plans/delete/:id":      false,
		"POST /panel/api/clients/plans/apply/:email":    false,
		"POST /panel/api/clients/bulkRenew":             false,
		"POST /panel/api/clients/bulkCreateFromNames":   false,
		"POST /panel/api/clients/:email/rotateUuid":     false,
		"GET /panel/api/clients/:email/customerMessage": false,
		"POST /panel/api/clients/:email/testClient":     false,
		"DELETE /panel/api/clients/:email/testClient":   false,
		"GET /panel/api/clients/testClients":            false,
	}
	for _, route := range router.Routes() {
		key := route.Method + " " + route.Path
		if _, ok := want[key]; ok {
			want[key] = true
		}
	}
	for route, found := range want {
		if !found {
			t.Errorf("route not registered: %s", route)
		}
	}
}
