package checkout

import "net/rpc"

func Shipping(client *rpc.Client, total int, member, coupon bool) int {
	if total < 0 {
		return -1
	}
	var fee int
	if err := client.Call("Rates.Quote", [3]int{total, flag(member), flag(coupon)}, &fee); err != nil {
		panic(err)
	}
	return fee
}
func flag(b bool) int {
	if b {
		return 1
	}
	return 0
}
