package serialization

import (
	"encoding/json"
	"encodingvalues"
)

type switchPayload struct{ Value any }

func BoxedScalarFirst(id encodingvalues.Unsupported, selector int) {
	var payload switchPayload
	switch selector {
	case 0:
		payload = switchPayload{Value: id}
	case 1:
		payload = switchPayload{Value: "plain 1"}
	case 2:
		payload = switchPayload{Value: "plain 2"}
	case 3:
		payload = switchPayload{Value: "plain 3"}
	case 4:
		payload = switchPayload{Value: "plain 4"}
	case 5:
		payload = switchPayload{Value: "plain 5"}
	case 6:
		payload = switchPayload{Value: "plain 6"}
	case 7:
		payload = switchPayload{Value: "plain 7"}
	case 8:
		payload = switchPayload{Value: "plain 8"}
	default:
		payload = switchPayload{Value: "plain 9"}
	}
	json.Marshal(payload.Value) // want "does not declare json serialization"
}

func BoxedScalarLast(id encodingvalues.Unsupported, selector int) {
	var payload switchPayload
	switch selector {
	case 0:
		payload = switchPayload{Value: "plain 0"}
	case 1:
		payload = switchPayload{Value: "plain 1"}
	case 2:
		payload = switchPayload{Value: "plain 2"}
	case 3:
		payload = switchPayload{Value: "plain 3"}
	case 4:
		payload = switchPayload{Value: "plain 4"}
	case 5:
		payload = switchPayload{Value: "plain 5"}
	case 6:
		payload = switchPayload{Value: "plain 6"}
	case 7:
		payload = switchPayload{Value: "plain 7"}
	case 8:
		payload = switchPayload{Value: "plain 8"}
	default:
		payload = switchPayload{Value: id}
	}
	json.Marshal(payload.Value) // want "does not declare json serialization"
}

func BoxedScalarEighth(id encodingvalues.Unsupported, selector int) {
	var payload switchPayload
	switch selector {
	case 0:
		payload = switchPayload{Value: "plain 0"}
	case 1:
		payload = switchPayload{Value: "plain 1"}
	case 2:
		payload = switchPayload{Value: "plain 2"}
	case 3:
		payload = switchPayload{Value: "plain 3"}
	case 4:
		payload = switchPayload{Value: "plain 4"}
	case 5:
		payload = switchPayload{Value: "plain 5"}
	case 6:
		payload = switchPayload{Value: "plain 6"}
	default:
		payload = switchPayload{Value: id}
	}
	json.Marshal(payload.Value) // want "does not declare json serialization"
}

func BoxedPlainScalars(id encodingvalues.Unsupported, selector int) {
	var payload switchPayload
	switch selector {
	case 0:
		payload = switchPayload{Value: "plain 0"}
	case 1:
		payload = switchPayload{Value: "plain 1"}
	case 2:
		payload = switchPayload{Value: "plain 2"}
	case 3:
		payload = switchPayload{Value: "plain 3"}
	case 4:
		payload = switchPayload{Value: "plain 4"}
	case 5:
		payload = switchPayload{Value: "plain 5"}
	case 6:
		payload = switchPayload{Value: "plain 6"}
	case 7:
		payload = switchPayload{Value: "plain 7"}
	case 8:
		payload = switchPayload{Value: "plain 8"}
	default:
		payload = switchPayload{Value: "plain 9"}
	}
	json.Marshal(payload.Value)
}

func EncodeLoopCarriedScalar(id encodingvalues.Unsupported, flags []bool) {
	var payload switchPayload
	for _, load := range flags {
		if load {
			payload.Value = id
			continue
		}
		json.Marshal(payload.Value) // want "does not declare json serialization"
	}
}

func EncodeWithStableGuard(id encodingvalues.Unsupported, load bool) {
	var payload switchPayload
	for range 2 {
		if load {
			payload.Value = id
			continue
		}
		json.Marshal(payload.Value)
	}
}
