package synccore

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
)

const (
	parryTournamentSearchURL = "https://grpcweb.parry.gg/parrygg.services.TournamentService/GetTournaments"
	parrySearchMediaType     = "application/grpc-web+proto"
	parryCompleted           = 4
)

type parrySearchTournament struct {
	owner, slug string
	aliases     []string
	start       int64
	events      []parrySearchEvent
}

type parrySearchEvent struct {
	id          string
	entrantSize uint64
	slug        string
	state       uint64
}

// The public tournament finder uses unary gRPC-Web. Only the fields needed to
// identify an edition and its completed events are decoded here.
func searchParryTournaments(client HTTPDoer, name string, cursor []byte) ([]parrySearchTournament, []byte, error) {
	filter := parryProtoBytes(nil, 4, []byte(name)) // TournamentsFilter.name
	page := protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), 50)
	if len(cursor) > 0 {
		page = parryProtoBytes(page, 2, cursor)
	}
	request := parryProtoBytes(nil, 1, filter)
	request = parryProtoBytes(request, 3, page)
	frame := binary.BigEndian.AppendUint32([]byte{0}, uint32(len(request)))
	req, err := http.NewRequest(http.MethodPost, parryTournamentSearchURL, bytes.NewReader(append(frame, request...)))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", parrySearchMediaType)
	req.Header.Set("X-Grpc-Web", "1")
	req.Header.Set("Origin", "https://parry.gg")
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != http.StatusOK || mediaType != parrySearchMediaType {
		return nil, nil, fmt.Errorf("Parry search returned HTTP %d (%s)", resp.StatusCode, mediaType)
	}
	payload, err := readParrySearchResponse(resp.Body)
	if err != nil {
		return nil, nil, err
	}
	return decodeParrySearchPage(payload)
}

func readParrySearchResponse(body io.Reader) ([]byte, error) {
	var payload []byte
	for {
		var header [5]byte
		if _, err := io.ReadFull(body, header[:]); err != nil {
			return nil, fmt.Errorf("read Parry search response: %w", err)
		}
		size := binary.BigEndian.Uint32(header[1:])
		if size > 16<<20 {
			return nil, fmt.Errorf("Parry search frame exceeds 16 MiB")
		}
		data := make([]byte, size)
		if _, err := io.ReadFull(body, data); err != nil {
			return nil, fmt.Errorf("read Parry search frame: %w", err)
		}
		switch {
		case header[0] == 0 && payload == nil:
			payload = data
		case header[0] == 0x80:
			for _, line := range strings.Split(string(data), "\r\n") {
				key, value, _ := strings.Cut(line, ":")
				if strings.EqualFold(key, "grpc-status") {
					if strings.TrimSpace(value) == "0" && payload != nil {
						return payload, nil
					}
					return nil, fmt.Errorf("Parry search returned gRPC status %s", strings.TrimSpace(value))
				}
			}
			return nil, fmt.Errorf("Parry search omitted its gRPC status")
		default:
			return nil, fmt.Errorf("unexpected Parry search frame type %d", header[0])
		}
	}
}

func parryProtoBytes(dst []byte, number protowire.Number, value []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(dst, number, protowire.BytesType), value)
}

type parryProtoFields struct {
	bytes   map[protowire.Number][][]byte
	varints map[protowire.Number]uint64
}

func decodeParryProto(data []byte) (parryProtoFields, error) {
	fields := parryProtoFields{map[protowire.Number][][]byte{}, map[protowire.Number]uint64{}}
	for len(data) > 0 {
		number, kind, size := protowire.ConsumeField(data)
		if size < 0 {
			return fields, protowire.ParseError(size)
		}
		_, _, tagSize := protowire.ConsumeTag(data)
		value := data[tagSize:size]
		switch kind {
		case protowire.BytesType:
			decoded, _ := protowire.ConsumeBytes(value)
			fields.bytes[number] = append(fields.bytes[number], decoded)
		case protowire.VarintType:
			fields.varints[number], _ = protowire.ConsumeVarint(value)
		}
		data = data[size:]
	}
	return fields, nil
}

func (f parryProtoFields) value(number protowire.Number) []byte {
	values := f.bytes[number]
	if len(values) == 0 {
		return nil
	}
	return values[len(values)-1]
}

func decodeParrySearchPage(payload []byte) ([]parrySearchTournament, []byte, error) {
	response, err := decodeParryProto(payload)
	if err != nil {
		return nil, nil, err
	}
	var tournaments []parrySearchTournament
	for _, value := range response.bytes[1] {
		entry, err := decodeParryProto(value)
		if err != nil {
			return nil, nil, err
		}
		start, err := decodeParryProto(entry.value(9))
		if err != nil {
			return nil, nil, err
		}
		tournament := parrySearchTournament{owner: string(entry.value(15)), start: int64(start.varints[1])}
		for _, value := range entry.bytes[16] {
			slug, err := decodeParryProto(value)
			if err != nil {
				return nil, nil, err
			}
			switch slug.varints[2] {
			case 1: // Current canonical slug.
				tournament.slug = string(slug.value(1))
			case 2: // Previous canonical slug.
				tournament.aliases = append(tournament.aliases, string(slug.value(1)))
			}
		}
		for _, value := range entry.bytes[13] {
			event, err := decodeParryProto(value)
			if err != nil {
				return nil, nil, err
			}
			tournament.events = append(tournament.events, parrySearchEvent{id: string(event.value(1)), entrantSize: event.varints[9], slug: string(event.value(13)), state: event.varints[12]})
		}
		tournaments = append(tournaments, tournament)
	}
	pagination, err := decodeParryProto(response.value(3))
	if err != nil {
		return nil, nil, err
	}
	if pagination.varints[2] == 0 {
		return tournaments, nil, nil
	}
	cursor := pagination.value(1)
	if len(cursor) == 0 {
		return nil, nil, fmt.Errorf("Parry search omitted the next page cursor")
	}
	return tournaments, cursor, nil
}
