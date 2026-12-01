//go:build linux

package main

// A virtual keyboard and mouse through /dev/uinput, in pure Go. duo-desktop.service lets Duo use
// it only while the desktop runs.

import (
	"encoding/binary"
	"os"
	"syscall"
	"unsafe"
)

const (
	uiSetEvBit   = 0x40045564 // UI_SET_EVBIT
	uiSetKeyBit  = 0x40045565 // UI_SET_KEYBIT
	uiSetRelBit  = 0x40045566 // UI_SET_RELBIT
	uiDevSetup   = 0x405C5503 // UI_DEV_SETUP (struct uinput_setup, 92 bytes)
	uiDevCreate  = 0x5501
	uiDevDestroy = 0x5502
)

type uinputDev struct{ f *os.File }

func uiCtl(f *os.File, req, arg uintptr) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), req, arg); e != 0 {
		return e
	}
	return nil
}

// newUinput makes a device with these keys (or buttons) and relative axes.
func newUinput(name string, keys, rels []int) (deskSink, error) {
	f, err := os.OpenFile("/dev/uinput", os.O_WRONLY, 0)
	if err != nil {
		return nil, err
	}
	err = uiCtl(f, uiSetEvBit, evKey)
	for _, k := range keys {
		if err == nil {
			err = uiCtl(f, uiSetKeyBit, uintptr(k))
		}
	}
	if len(rels) > 0 && err == nil {
		err = uiCtl(f, uiSetEvBit, evRel)
	}
	for _, r := range rels {
		if err == nil {
			err = uiCtl(f, uiSetRelBit, uintptr(r))
		}
	}
	// struct uinput_setup: bus, vendor, product, version (u16), name[80], ff_effects_max (u32)
	var setup [92]byte
	for i, v := range []uint16{0x06, 0x4455, uint16(len(rels) + 1), 1} { // BUS_VIRTUAL
		binary.LittleEndian.PutUint16(setup[i*2:], v)
	}
	copy(setup[8:87], name)
	if err == nil {
		err = uiCtl(f, uiDevSetup, uintptr(unsafe.Pointer(&setup[0])))
	}
	if err == nil {
		err = uiCtl(f, uiDevCreate, 0)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return &uinputDev{f}, nil
}

func (d *uinputDev) send(evs ...deskEvent) error {
	var b []byte
	for _, e := range evs {
		b = append(b, inputEvent(e.typ, e.code, e.val)...)
	}
	b = append(b, inputEvent(0, 0, 0)...)
	_, err := d.f.Write(b)
	return err
}

func (d *uinputDev) close() {
	uiCtl(d.f, uiDevDestroy, 0)
	d.f.Close()
}
