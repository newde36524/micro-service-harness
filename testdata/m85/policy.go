package debit

import "net/rpc"

type Policy interface{ Check(string) error }
type Remote struct{ Client *rpc.Client }

func (r Remote) Check(id string) error {
	var reply bool
	return r.Client.Call("Risk.Check", id, &reply)
}
