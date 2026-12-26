// SPDX-License-Identifier: GPL-2.0-only

package stream

import (
	"errors"
	"io"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
)

const (
	videoMTU = 1200 // as pion's own tracks

	// A key frame at 3840x2160 is hundreds of packets. Sent at once, they
	// overflow the browser's receive buffer (208 KB on Linux, about 90
	// packets). So at most burstPackets go out every burstGap, which is about
	// 100 Mbit/s. Most pictures at 1080p fit into one burst.
	burstPackets = 10
	burstGap     = time.Millisecond
)

// frame is one picture and when it was captured and encoded.
type frame struct {
	au  []byte
	key bool
	at  time.Time
}

// pacer sends the pictures of the video track, each one spread over time.
type pacer struct {
	write      func(*rtp.Packet) error
	packetizer rtp.Packetizer
	last       time.Time // of the last picture sent
	rest       float64   // of a timestamp tick
}

func newPacer(write func(*rtp.Packet) error) *pacer {
	return &pacer{
		write:      write,
		packetizer: rtp.NewPacketizer(videoMTU, 0, 0, &codecs.H264Payloader{}, rtp.NewRandomSequencer(), videoClock),
		last:       time.Now(),
	}
}

// send sends one picture and returns when its last packet is out or stop is
// closed.
func (p *pacer) send(f frame, stop <-chan struct{}) error {
	// Timestamps follow real time, gaps included (no signal, a resolution
	// change), so audio and video stay in sync.
	d := f.at.Sub(p.last)
	if d <= 0 {
		d = time.Second / 60
	}
	d = min(d, 30*time.Second)
	p.last = f.at
	ticks := d.Seconds()*videoClock + p.rest
	p.rest = ticks - float64(uint32(ticks))

	var failed error
	for i, pkt := range p.packetizer.Packetize(f.au, uint32(ticks)) {
		if i > 0 && i%burstPackets == 0 {
			// Not on a fixed schedule: after a delay, the packets that are late
			// would go out at once.
			select {
			case <-stop:
				return failed
			case <-time.After(burstGap):
			}
		}
		if err := p.write(pkt); err != nil && !errors.Is(err, io.ErrClosedPipe) {
			failed = err
		}
	}
	return failed
}

// sendVideo sends the pictures that run captured, until frames is closed.
// The encoder meanwhile works on the next one.
func (h *Hub) sendVideo(frames <-chan frame, stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	p := newPacer(h.track.WriteRTP)
	for f := range frames {
		if h.held() { // a switch began: it is of the computer before
			h.wantIDR.Store(true)
			continue
		}
		h.logSwitch(true, "first picture sent, %d bytes, key frame %t", len(f.au), f.key)
		if err := p.send(f, stop); err != nil {
			h.log.Printf("video write: %v", err)
		}
	}
}

// videoClock is the video track's RTP clock rate.
const videoClock = 90000

func newVideoTrack() (*webrtc.TrackLocalStaticRTP, error) {
	return webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{
		MimeType: webrtc.MimeTypeH264, ClockRate: videoClock, SDPFmtpLine: h264Fmtp,
	}, "video", "skvm")
}
