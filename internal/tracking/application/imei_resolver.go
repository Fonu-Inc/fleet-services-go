package application

type DeviceIdentity struct {
	IMEI        string `json:"imei"`
	TenantID    string `json:"tenant_id"`
	VehicleUUID string `json:"vehicle_uuid"`
	DeviceID    string `json:"device_id"`
	Suspended   bool   `json:"suspended,omitempty"`
}

type IMEIResolver interface {
	Resolve(imei string) (*DeviceIdentity, error)
	Upsert(identity DeviceIdentity) error
	Evict(imei string) error
}
