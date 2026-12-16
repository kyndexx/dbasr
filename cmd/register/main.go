package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"

	"online_asr_go/device"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	creds := device.NewCredentials()
	fmt.Printf("[INFO] Generated CDID: %s\n", creds.CDID)

	fmt.Println("[INFO] Registering device...")
	if err := creds.Register(); err != nil {
		log.Fatalf("Register failed: %v", err)
	}
	fmt.Printf("[INFO] Registered! DeviceID=%s InstallID=%s\n", creds.DeviceID, creds.InstallID)

	fmt.Println("[INFO] Getting ASR token...")
	if err := creds.GetToken(); err != nil {
		log.Fatalf("GetToken failed: %v", err)
	}
	fmt.Printf("[INFO] Got token: %s\n", creds.Token)

	credPath := "credentials.json"
	if len(os.Args) > 1 {
		credPath = os.Args[1]
	}
	data, _ := json.MarshalIndent(creds, "", "  ")
	os.WriteFile(credPath, data, 0644)
	fmt.Printf("[INFO] Credentials saved to %s\n", credPath)
}
