package city

// Kerbside says whether a rider can stand at junction n: on a street, not an
// expressway, a slip road or a border bridge.
func (c *City) Kerbside(n int32) bool {
	ok := func(e Edge) bool {
		s := c.Seg(e)
		return s.Class != Motorway && s.Class != Link && !s.Border
	}
	for _, e := range c.Out(n) {
		if ok(e) {
			return true
		}
	}
	for _, e := range c.In(n) {
		if ok(e) {
			return true
		}
	}
	return false
}
