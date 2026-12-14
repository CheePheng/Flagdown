//go:build js && wasm

// Command engine is the Flagdown engine compiled to WebAssembly. The page runs
// it in a Web Worker (web/src/engine.worker.ts), so the map stays smooth while
// the city plays. It skips fmt and encoding/json to keep the download small.
package main

import (
	_ "embed"
	"encoding/binary"
	"math"
	"strconv"
	"syscall/js"

	"github.com/CheePheng/Flagdown/city"
	"github.com/CheePheng/Flagdown/sim"
)

// The city the page opens on, an hour and a half into rush hour, saved by
// go run ./cmd/snapshot when the site is built.
//
//go:embed start.snap
var startSnap []byte

var (
	c     *city.City
	w     *sim.World
	acc   int64
	mine  int32 = -1
	out   []byte
	stats []byte
)

func main() {
	c = city.Default()
	api := js.Global().Get("Object").New()
	fn := func(name string, f func(a []js.Value) any) {
		api.Set(name, js.FuncOf(func(_ js.Value, a []js.Value) any { return f(a) }))
	}
	fn("roads", func([]js.Value) any { return bytesToJS(roads()) })
	fn("start", func([]js.Value) any {
		var err error
		if w, err = sim.Load(c, startSnap); err != nil {
			return err.Error()
		}
		acc, mine = 0, -1
		return nil
	})
	fn("conditions", func(a []js.Value) any {
		w.SetConditions(sim.Conditions{Rush: a[0].Bool(), Rain: a[1].Bool(), Jam: a[2].Bool()})
		return nil
	})
	fn("advance", func(a []js.Value) any {
		acc += int64(a[0].Float())
		for acc >= w.Cfg.Step {
			w.Step()
			acc -= w.Cfg.Step
		}
		return nil
	})
	fn("call", func(a []js.Value) any {
		mine = w.Call(city.Point{X: int32(a[0].Float() * 10), Y: int32(a[1].Float() * 10)})
		return mine
	})
	fn("frame", func(a []js.Value) any {
		b := frame(sim.Strategy(a[0].Int()))
		return bytesToJS(b)
	})
	fn("stats", func([]js.Value) any { return string(statsJSON()) })
	js.Global().Set("flagdown", api)
	js.Global().Call("flagdownReady")
	select {}
}

func bytesToJS(b []byte) js.Value {
	u := js.Global().Get("Uint8Array").New(len(b))
	js.CopyBytesToJS(u, b)
	return u
}

func f32(b []byte, v float32) []byte { return binary.LittleEndian.AppendUint32(b, math.Float32bits(v)) }
func u32(b []byte, v uint32) []byte  { return binary.LittleEndian.AppendUint32(b, v) }

// roads packs every road piece for drawing: a header (pieces, points), one
// byte per piece (the class in the low 3 bits, 8 for a border crossing, 16
// for a road near one), padding to 4 bytes, the first point of each piece
// (pieces+1 entries), then the points in metres.
func roads() []byte {
	n := len(c.Segs)
	points := 0
	for i := range c.Segs {
		points += len(c.Segs[i].Shape)
	}
	b := make([]byte, 0, 8+n+4+4*(n+1)+8*points)
	b = u32(b, uint32(n))
	b = u32(b, uint32(points))
	for i := range c.Segs {
		s := &c.Segs[i]
		cls := byte(s.Class)
		if s.Border {
			cls |= 8
		}
		if s.NearBorder {
			cls |= 16
		}
		b = append(b, cls)
	}
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	at := 0
	for i := range c.Segs {
		b = u32(b, uint32(at))
		at += len(c.Segs[i].Shape)
	}
	b = u32(b, uint32(at))
	for i := range c.Segs {
		for _, p := range c.Segs[i].Shape {
			b = f32(b, float32(p.X)/10)
			b = f32(b, float32(p.Y)/10)
		}
	}
	return b
}

func nodeXY(n int32) (float32, float32) {
	return float32(c.Nodes[n].X) / 10, float32(c.Nodes[n].Y) / 10
}

func carXY(car *sim.Car) (float32, float32) {
	if e, pos := car.Where(c); e >= 0 {
		return c.PointAt(e, pos)
	}
	return nodeXY(car.Node)
}

// frame packs one fleet for drawing: car count, waiting count, then per car
// x, y, state, and the pickup it is heading to (NaN when none), then per
// waiting rider x, y and seconds waited. Positions are in metres.
func frame(s sim.Strategy) []byte {
	f := w.Fleets[s]
	waiting := f.Waiting()
	b := out[:0]
	b = u32(b, uint32(len(f.Cars)))
	b = u32(b, uint32(len(waiting)))
	nan := float32(math.NaN())
	for i := range f.Cars {
		car := &f.Cars[i]
		x, y := carXY(car)
		tx, ty := nan, nan
		if car.State == sim.ToPickup {
			tx, ty = nodeXY(car.Rider().From)
		}
		b = f32(b, x)
		b = f32(b, y)
		b = f32(b, float32(car.State))
		b = f32(b, tx)
		b = f32(b, ty)
	}
	for _, r := range waiting {
		x, y := nodeXY(r.From)
		b = f32(b, x)
		b = f32(b, y)
		b = f32(b, float32(w.Now-r.At)/1000)
	}
	out = b
	return b
}

// statsJSON reports both fleets' last ten minutes, the cars busy right now
// and the visitor's ride.
func statsJSON() []byte {
	b := stats[:0]
	b = append(b, `{"now":`...)
	b = strconv.AppendInt(b, w.Now, 10)
	b = append(b, `,"fleets":[`...)
	for k, f := range w.Fleets {
		if k > 0 {
			b = append(b, ',')
		}
		r := w.Recent(f)
		b = append(b, `{"busy":`...)
		b = strconv.AppendInt(b, int64(len(f.Cars)-f.FreeCars()), 10)
		b = append(b, `,"waiting":`...)
		b = strconv.AppendInt(b, int64(len(f.Waiting())), 10)
		b = append(b, `,"asked":`...)
		b = strconv.AppendInt(b, int64(r.Asked), 10)
		b = append(b, `,"picked":`...)
		b = strconv.AppendInt(b, int64(r.Picked), 10)
		b = append(b, `,"gaveUp":`...)
		b = strconv.AppendInt(b, int64(r.GaveUp), 10)
		b = append(b, `,"avgWait":`...)
		b = strconv.AppendFloat(b, r.AvgWait(), 'f', 1, 64)
		b = append(b, `,"emptyKm":`...)
		b = strconv.AppendFloat(b, r.EmptyKmPerPickup(), 'f', 2, 64)
		b = append(b, '}')
	}
	b = append(b, `],"cars":`...)
	b = strconv.AppendInt(b, int64(len(w.Fleets[0].Cars)), 10)
	b = append(b, `,"ride":`...)
	if r := w.Mine(mine); r != nil {
		x, y := nodeXY(r.From)
		b = append(b, `{"id":`...)
		b = strconv.AppendInt(b, int64(r.ID), 10)
		b = append(b, `,"x":`...)
		b = strconv.AppendFloat(b, float64(x), 'f', 1, 32)
		b = append(b, `,"y":`...)
		b = strconv.AppendFloat(b, float64(y), 'f', 1, 32)
		b = append(b, `,"fleets":[`...)
		for k, st := range r.In {
			if k > 0 {
				b = append(b, ',')
			}
			b = append(b, `{"status":`...)
			b = strconv.AppendInt(b, int64(st.Status), 10)
			b = append(b, `,"waited":`...)
			end := w.Now
			if st.Status >= sim.InCar && st.Status != sim.GaveUp {
				end = st.PickedAt
			} else if st.Status == sim.GaveUp {
				end = st.DoneAt
			}
			b = strconv.AppendInt(b, (end-r.At)/1000, 10)
			b = append(b, `,"eta":`...)
			b = strconv.AppendInt(b, int64(st.ETA)/1000, 10)
			if st.Status == sim.CarComing {
				car := &w.Fleets[k].Cars[st.Car]
				cx, cy := carXY(car)
				b = append(b, `,"cx":`...)
				b = strconv.AppendFloat(b, float64(cx), 'f', 1, 32)
				b = append(b, `,"cy":`...)
				b = strconv.AppendFloat(b, float64(cy), 'f', 1, 32)
				b = append(b, `,"left":`...)
				b = strconv.AppendInt(b, int64(city.PathTime(car.PathLeft(), w.Times()))/1000, 10)
			}
			b = append(b, '}')
		}
		b = append(b, `]}`...)
	} else {
		b = append(b, `null`...)
	}
	b = append(b, '}')
	stats = b
	return b
}
