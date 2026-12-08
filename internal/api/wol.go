package api

import (
	"errors"
	"log"
	"net"
	"net/http"
	"time"
)

// sendWOL envia o magic packet para o endereço de broadcast (porta 9).
func sendWOL(mac string) error {
	hw, err := net.ParseMAC(mac)
	if err != nil {
		return err
	}
	if len(hw) != 6 {
		return errors.New("MAC inválido")
	}

	packet := make([]byte, 6+16*6)
	for i := 0; i < 6; i++ {
		packet[i] = 0xFF
	}
	for i := 0; i < 16; i++ {
		copy(packet[6+i*6:], hw)
	}

	baddr := &net.UDPAddr{IP: net.IPv4bcast, Port: 9}
	conn, err := net.DialUDP("udp4", nil, baddr)
	if err != nil {
		return err
	}
	defer conn.Close()

	if err := conn.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	_, err = conn.Write(packet)
	return err
}

// WakeHandler trata POST /wake . Espera {"mac":"aa:bb:cc:dd:ee:ff"}.
func (s *Server) WakeHandler(w http.ResponseWriter, r *http.Request) {
	if err := sendWOL(s.cfg.WakeMAC); err != nil {
		log.Printf("[wol] falha ao enviar magic packet: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "falha ao enviar Wake-on-LAN"})
		return
	}

	w.WriteHeader(http.StatusAccepted)
	w.Write([]byte("sent"))
}
