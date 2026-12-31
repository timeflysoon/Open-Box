package clientapp

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"
)

// ShareDeviceView 是「共享给客户端」设备的对外外形。
type ShareDeviceView struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	CustomName   bool   `json:"customName"`
	Origin       string `json:"origin"`
	Via          string `json:"via"`
	ClientID     string `json:"clientId,omitempty"`
	ReportedName string `json:"reportedName,omitempty"`
	DeviceModel  string `json:"deviceModel,omitempty"`
	Platform     string `json:"platform,omitempty"`
	AppVersion   string `json:"appVersion,omitempty"`
	ServerID     string `json:"serverId,omitempty"`
	ServerName   string `json:"serverName,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
	LastSyncAt   int64  `json:"lastSyncAt"`
	LastSyncFrom string `json:"lastSyncFrom"`
}

type shareDevice struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	CustomName   bool   `json:"customName,omitempty"`
	Origin       string `json:"origin,omitempty"`
	Via          string `json:"via,omitempty"`
	ClientID     string `json:"clientId,omitempty"`
	ReportedName string `json:"reportedName,omitempty"`
	DeviceModel  string `json:"deviceModel,omitempty"`
	Platform     string `json:"platform,omitempty"`
	AppVersion   string `json:"appVersion,omitempty"`
	ServerID     string `json:"serverId,omitempty"`
	ServerName   string `json:"serverName,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
	LastSyncAt   int64  `json:"lastSyncAt,omitempty"`
	LastSyncFrom string `json:"lastSyncFrom,omitempty"`
}

func sanitizeDeviceName(name string) (string, error) {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name))
	if utf8.RuneCountInString(name) > 64 {
		name = string([]rune(name)[:64])
	}
	return name, nil
}

func toShareDeviceView(d *shareDevice) ShareDeviceView {
	origin := d.Origin
	if origin == "" {
		origin = "share"
	}
	return ShareDeviceView{ID: d.ID, Name: d.Name, CustomName: d.CustomName, Origin: origin, Via: d.Via,
		ClientID: d.ClientID, ReportedName: d.ReportedName, DeviceModel: d.DeviceModel,
		Platform: d.Platform, AppVersion: d.AppVersion,
		ServerID: d.ServerID, ServerName: d.ServerName, CreatedAt: d.CreatedAt,
		LastSyncAt: d.LastSyncAt, LastSyncFrom: d.LastSyncFrom}
}

// ShareDevices 列出「共享给客户端」的已配对设备。
func (s *Service) ShareDevices(ctx context.Context) ([]ShareDeviceView, error) {
	var st state
	if _, err := s.Store.Load(stateFile, &st); err != nil {
		return nil, err
	}
	out := make([]ShareDeviceView, 0, len(st.ShareDevices))
	for _, d := range st.ShareDevices {
		if d != nil && d.ID != "" {
			out = append(out, toShareDeviceView(d))
		}
	}
	return out, nil
}

func (s *Service) RenameShareDevice(ctx context.Context, id, name string) (ShareDeviceView, error) {
	var view ShareDeviceView
	found := false
	err := s.updateState(func(st *state) error {
		for _, d := range st.ShareDevices {
			if d != nil && d.ID == id {
				d.Name = name
				d.CustomName = name != ""
				if d.Origin == "" {
					d.Origin = "share"
				}
				view = toShareDeviceView(d)
				found = true
				return nil
			}
		}
		return ErrDeviceNotFound
	})
	if err != nil {
		if errors.Is(err, ErrDeviceNotFound) {
			return ShareDeviceView{}, ErrDeviceNotFound
		}
		return ShareDeviceView{}, err
	}
	if !found {
		return ShareDeviceView{}, ErrDeviceNotFound
	}
	return view, nil
}

func (s *Service) DeleteShareDevice(ctx context.Context, id string) error {
	found := false
	err := s.updateState(func(st *state) error {
		for i, d := range st.ShareDevices {
			if d != nil && d.ID == id {
				st.ShareDevices = append(st.ShareDevices[:i], st.ShareDevices[i+1:]...)
				found = true
				return nil
			}
		}
		return ErrDeviceNotFound
	})
	if errors.Is(err, ErrDeviceNotFound) || !found {
		return ErrDeviceNotFound
	}
	return err
}

// recordShareDevice 在共享网络配对成功后登记客户端设备。
func (s *Service) recordShareDevice(ctx context.Context, serverID, serverName string, meta DeviceMeta) error {
	meta = meta.normalized()
	id, err := randomDeviceID(s.Rand)
	if err != nil {
		return err
	}
	dev := &shareDevice{ID: id, Origin: "share", Via: "share",
		ClientID: meta.ClientID, ReportedName: meta.ReportedName, DeviceModel: meta.DeviceModel,
		Platform: meta.Platform, AppVersion: meta.AppVersion,
		ServerID: serverID, ServerName: serverName, CreatedAt: s.now().UnixMilli()}
	return s.updateState(func(st *state) error {
		list := append([]*shareDevice{}, st.ShareDevices...)
		list = append(list, dev)
		if len(list) > maxDevices {
			list = list[len(list)-maxDevices:]
		}
		st.ShareDevices = list
		return nil
	})
}
