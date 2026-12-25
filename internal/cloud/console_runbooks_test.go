package cloud

import "testing"

func TestConsoleRunbooks(t *testing.T) {
	c := NewConsole("https://app.example.com/", "shop")
	if got, want := c.Runbooks("prod", "error-rate"), "https://app.example.com/forge/p/shop/observability/runbooks?alert=error-rate&env=prod"; got != want {
		t.Errorf("Runbooks = %s, want %s", got, want)
	}
	if got, want := c.Runbooks("", "OrdersBacklog"), "https://app.example.com/forge/p/shop/observability/runbooks?alert=OrdersBacklog"; got != want {
		t.Errorf("Runbooks without env = %s, want %s", got, want)
	}
	if got := (Console{}).Runbooks("prod", "x"); got != "" {
		t.Errorf("a console with no project linked %s", got)
	}
}
