package WebUI

// FlowRule: Precedence and QosRef have no omitempty, because 0 is a valid value that PCF reads.
type FlowRule struct {
	Filter     string `json:"filter,omitempty" yaml:"filter" bson:"filter" mapstructure:"filter"`
	Precedence int    `json:"precedence" yaml:"precedence" bson:"precedence" mapstructure:"precedence"`
	Snssai     string `json:"snssai,omitempty" yaml:"snssai" bson:"snssai" mapstructure:"snssai"`
	Dnn        string `json:"dnn,omitempty" yaml:"dnn" bson:"dnn" mapstructure:"dnn"`
	QosRef     int    `json:"qosRef" yaml:"qosRef" bson:"qosRef" mapstructure:"qosRef"`
}
