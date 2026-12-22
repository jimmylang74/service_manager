package manager

import (
	"time"

	"service-manager/internal/config"
)

// ServiceStatus represents the status of a managed service for API responses.
type ServiceStatus struct {
	Name             string                `json:"name"`
	Status           string                `json:"status"`
	Pid              int                   `json:"pid"`
	StartTime        string                `json:"start_time,omitempty"`
	Uptime           string                `json:"uptime,omitempty"`
	Executable       string                `json:"executable,omitempty"`
	Arguments        []string              `json:"arguments,omitempty"`
	WorkingDirectory string                `json:"working_directory,omitempty"`
	Environment      map[string]string     `json:"environment,omitempty"`
	Restart          *config.RestartPolicy `json:"restart,omitempty"`
	Enabled          bool                  `json:"enabled"`
}

// ServiceInfo returns status information for a single service.
func (m *Manager) ServiceInfo(name string) (*ServiceStatus, bool) {
	mp, ok := m.Supervisor().Get(name)
	if !ok {
		return nil, false
	}
	info := &ServiceStatus{
		Name:   name,
		Status: string(mp.Status()),
		Pid:    mp.Pid(),
	}
	if mp.Status() == "running" {
		info.StartTime = mp.StartTime().Format("2006-01-02 15:04:05")
		info.Uptime = time.Since(mp.StartTime()).Round(time.Second).String()
	}

	// Attach config details
	cfg := m.Loader().Get()
	if cfg != nil {
		for _, svc := range cfg.Services {
			if svc.Name == name {
				info.Executable = svc.Executable
				info.Arguments = append([]string{}, svc.Arguments...)
				info.WorkingDirectory = svc.WorkingDirectory
				if svc.Environment != nil {
					info.Environment = make(map[string]string, len(svc.Environment))
					for k, v := range svc.Environment {
						info.Environment[k] = v
					}
				}
				rp := svc.Restart
				info.Restart = &rp
				info.Enabled = svc.IsEnabled()
				break
			}
		}
	}
	return info, true
}

// AllServiceStatus returns status of all managed services.
func (m *Manager) AllServiceStatus() []ServiceStatus {
	var result []ServiceStatus
	for name := range m.Supervisor().List() {
		if info, ok := m.ServiceInfo(name); ok {
			result = append(result, *info)
		}
	}
	return result
}

// ConfigServices returns the raw service configs.
func (m *Manager) ConfigServices() []config.ServiceConfig {
	cfg := m.Loader().Get()
	if cfg == nil {
		return nil
	}
	return cfg.Services
}
