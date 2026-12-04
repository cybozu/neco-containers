package main

import (
	"encoding/json"
)

const (
	// BMC Log Collector ConfigMap
	bmcLogCollectorConfigMapName = "bmc-log-collector"
)

func bmcLogCollectorConfigMapData(machines []Machine) (map[string]string, error) {
	type machineSerialAndIP struct {
		Serial string `json:"serial"`
		BmcIP  string `json:"bmc_ipv4"`
		NodeIP string `json:"node_ipv4"`
	}

	var ml []machineSerialAndIP
	for _, machine := range machines {
		if machine.Spec.BMC.IPv4 == "" || !machine.hasIPv4() {
			continue
		}
		ml = append(ml, machineSerialAndIP{
			Serial: machine.Spec.Serial,
			BmcIP:  machine.Spec.BMC.IPv4,
			NodeIP: machine.Spec.IPv4[0],
		})
	}

	byteJSON, err := json.Marshal(ml)
	if err != nil {
		return nil, err
	}
	return map[string]string{"machineslist.json": string(byteJSON)}, nil
}
