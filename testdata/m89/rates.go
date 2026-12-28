package rates

type Rates struct{}

func (Rates) Quote(req [3]int, out *int) error {
	*out = fee(req)
	return nil
}
func fee(req [3]int) int {
	if req[0] >= 100 && (req[1] == 1 || req[2] == 1) {
		return 0
	}
	return 12
}
