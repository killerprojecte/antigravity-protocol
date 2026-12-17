package wire

import (
	"reflect"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
)

func TestCLI132ModelCatalogMetadataRoundTrip(t *testing.T) {
	const name = controlPrefix + "FetchAvailableModelsResponse"
	m, err := message(name)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   protoreflect.Name
		number protoreflect.FieldNumber
		typeID protoreflect.FullName
	}{
		{"model_modes", 19, "exa.codeium_common_pb.ModelMode"},
		{"model_upgrades", 20, "exa.codeium_common_pb.ModelUpgrade"},
	} {
		field := m.Descriptor().Fields().ByName(test.name)
		if field == nil || field.Number() != test.number || !field.IsList() || field.Kind() != protoreflect.MessageKind || field.Message().FullName() != test.typeID {
			t.Fatalf("catalog %s differs from its native repeated message field", test.name)
		}
	}
	want := decode(t, []byte(`{"modelModes":[{"id":"fixture-mode","displayName":"Fixture mode","description":"Synthetic model mode","defaultModelId":"fixture-model"}],"modelUpgrades":[{"sourceModelId":"fixture-old","targetModelId":"fixture-new","versionId":"fixture-version"}]}`))
	encoded, err := marshalMessage(name, want, false)
	if err != nil {
		t.Fatalf("1.5.32 model catalog metadata rejected: %v", err)
	}
	got, present, err := decodeMessage(name, encoded)
	if err != nil || !present || !reflect.DeepEqual(got, want) {
		t.Fatalf("1.5.32 model catalog metadata lost: got=%#v present=%t err=%v", got, present, err)
	}
}
