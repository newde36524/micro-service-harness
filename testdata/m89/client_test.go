package checkout

import (
	"example.org/shop/rates"
	"net"
	"net/rpc"
	"testing"
)

func localRates(t *testing.T) *rpc.Client {
	t.Helper()
	service := rpc.NewServer()
	if err := service.Register(rates.Rates{}); err != nil {
		t.Fatal(err)
	}
	a, b := net.Pipe()
	go service.ServeConn(a)
	c := rpc.NewClient(b)
	t.Cleanup(func() { c.Close() })
	return c
}
func TestShipping(t *testing.T) {
	client := localRates(t)
	if Shipping(client, 20, false, false) != 12 || Shipping(client, 100, false, false) != 12 || Shipping(client, 100, true, false) != 0 {
		t.Fatal("unexpected shipping")
	}
}
