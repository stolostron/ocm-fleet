package decodeflow

import (
	"encoding/json"
	"errors"

	"encodingvalues"
)

func OverlappingDecodeOutputs(valid encodingvalues.ID) (encodingvalues.ID, error) {
	id := valid
	if err := decodeAndClear(&id, (*string)(&id)); err != nil {
		return "", err
	}
	return id, nil // want "return may produce an empty encodingvalues.ID"
}

func DisjointDecodeOutputs() (encodingvalues.ID, error) {
	var id encodingvalues.ID
	var raw string
	if err := decodeAndClear(&id, &raw); err != nil {
		return "", err
	}
	return id, nil
}

//domain:boundary sql decode=destination
//domain:boundary text decode=raw
func decodeAndClear(destination *encodingvalues.ID, raw *string) error {
	if err := destination.Scan("valid"); err != nil {
		return err
	}
	*raw = ""
	return nil
}

func DecodePossibleVariadicDestination(include bool) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	var backing [1]any
	args := append(backing[:0], maybeOneDestination[any](include)...)
	args[:1][0] = &id
	if err := decodeDestinations(args...); err != nil {
		return "", err
	}
	return id, nil // want "return may produce an empty encodingvalues.ID"
}

func DecodeGuaranteedVariadicDestination(include bool) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	var backing [1]any
	args := append(backing[:0], maybeOneDestination[any](include)...)
	args[:1][0] = &id
	if err := decodeDestinations(args[:1]...); err != nil {
		return "", err
	}
	return id, nil
}

func maybeOneDestination[T any](include bool) []T {
	if include {
		return make([]T, 1)
	}
	return nil
}

//domain:boundary text decode=destinations
func decodeDestinations(destinations ...any) error {
	if len(destinations) == 0 {
		return nil
	}
	if len(destinations) > 1 {
		return errors.New("expected at most one destination")
	}
	destination, ok := destinations[0].(*encodingvalues.ID)
	if !ok {
		return errors.New("expected ID destination")
	}
	return destination.UnmarshalText([]byte("valid"))
}

//domain:constructors NewDecodedRecord NewClearedDecodedRecord NewRepairedDecodedRecord
//domain:serialization json
type decodedRecord struct{ Name string }

func (record decodedRecord) MarshalJSON() ([]byte, error) { return json.Marshal(record.Name) }

func (record *decodedRecord) UnmarshalJSON(data []byte) error {
	var name string
	if err := json.Unmarshal(data, &name); err != nil {
		return err
	}
	if name == "" {
		return errors.New("missing name")
	}
	*record = decodedRecord{Name: name}
	return nil
}

func NewDecodedRecord(data []byte) (decodedRecord, error) {
	var record decodedRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return decodedRecord{}, err
	}
	return record, nil
}

func NewClearedDecodedRecord(data []byte) (decodedRecord, error) {
	var record decodedRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return decodedRecord{}, err
	}
	record.Name = ""
	return record, nil // want "return may produce a zero decodeflow.decodedRecord"
}

func NewRepairedDecodedRecord(data []byte) (decodedRecord, error) {
	var record decodedRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return decodedRecord{}, err
	}
	record.Name = "valid"
	return record, nil
}

//domain:constructors NewRecordWithArray
type recordWithArray struct {
	Part [1]string
	Other string
}

func NewRecordWithArray(data []byte, keep bool) (recordWithArray, error) {
	value := recordWithArray{Part: [1]string{"present"}}
	if keep {
		value.Other = "still present"
		if err := json.Unmarshal(data, &value.Part); err != nil {
			return recordWithArray{}, err
		}
		return value, nil
	}
	if err := json.Unmarshal(data, &value.Part); err != nil {
		return recordWithArray{}, err
	}
	return value, nil // want "return may produce a zero decodeflow.recordWithArray"
}
