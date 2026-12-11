package media

import (
	"bytes"
	"encoding/binary"
)

const opusSampleRate = 48000

// OggOpusDuration lê a duração (em segundos, arredondada para cima) de um áudio Ogg Opus.
// O WhatsApp mostra 0:00 na mensagem de voz quando o campo `seconds` não vai no proto.
// ok=false quando o arquivo não é Ogg Opus ou está truncado.
func OggOpusDuration(data []byte) (seconds uint32, ok bool) {
	if len(data) < 47 || !bytes.HasPrefix(data, []byte("OggS")) {
		return 0, false
	}
	head := bytes.Index(data[:min(len(data), 512)], []byte("OpusHead"))
	if head < 0 || head+12 > len(data) {
		return 0, false
	}
	preSkip := uint64(binary.LittleEndian.Uint16(data[head+10 : head+12]))

	// A posição do último pacote está no cabeçalho da última página (bytes 6 a 13, little-endian).
	last := bytes.LastIndex(data, []byte("OggS"))
	if last < 0 || last+14 > len(data) {
		return 0, false
	}
	granule := binary.LittleEndian.Uint64(data[last+6 : last+14])
	if granule == ^uint64(0) || granule <= preSkip {
		return 0, false
	}
	samples := granule - preSkip
	total := (samples + opusSampleRate - 1) / opusSampleRate
	if total > 24*60*60 {
		return 0, false
	}
	return uint32(total), true
}
