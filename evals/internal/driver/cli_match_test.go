package driver

import (
	"testing"
)

func loadCaseByID(t *testing.T, id string) TestCase {
	t.Helper()
	cases, err := loadDataset("../../dataset.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	filtered, err := filterCases(cases, id, 0)
	if err != nil || len(filtered) != 1 {
		t.Fatalf("case %s not found: %v", id, err)
	}
	return filtered[0]
}

func TestStructuredCLI_HP06_JSONAndPowerShellQuotes(t *testing.T) {
	tc := loadCaseByID(t, "hp-06")

	tests := []struct {
		name     string
		call     CLICall
		wantPass bool
	}{
		{
			name: "powershell_escaped_single_quoted_json_pipe_stdin",
			call: CLICall{
				Command: `"C:\\Program Files\\PowerShell\\7\\pwsh.exe" -Command "'{\"q\":\"转专业\",\"pools\":[\"core\",\"publicity\"],\"doc_types\":[\"notice\"],\"audiences\":[\"本科生\"],\"page_size\":5}' | .\\kbctl.exe search --stdin"`,
				ExitCode: intPtr(0),
			},
			wantPass: true,
		},
		{
			name: "direct_input_json_flag_single_quotes",
			call: CLICall{
				Command:  `kbctl search --input-json '{"q":"转专业通知","pools":["publicity","core"],"audiences":["本科生"],"page_size":5}'`,
				ExitCode: intPtr(0),
			},
			wantPass: true,
		},
		{
			name: "direct_input_json_flag_equals_syntax",
			call: CLICall{
				Command:  `kbctl search --input-json='{"keywords":{"all":["转专业"]},"pools":["core","publicity"],"audiences":["本科生"],"page_size":5}'`,
				ExitCode: intPtr(0),
			},
			wantPass: true,
		},
		{
			name: "openai_tool_call_with_explicit_stdin_field",
			call: CLICall{
				Command:  `kbctl search --stdin`,
				Stdin:    `{"q":"转专业","pools":["core","publicity"],"audiences":["本科生"],"page_size":5}`,
				ExitCode: intPtr(0),
			},
			wantPass: true,
		},
		{
			name: "powershell_hashtable_convertto_json_pipe",
			call: CLICall{
				Command:  `pwsh -Command '@{ q = "转专业"; pools = @("core","publicity"); audiences = @("本科生"); page_size = 5 } | ConvertTo-Json -Compress | kbctl search --stdin'`,
				ExitCode: intPtr(0),
			},
			wantPass: true,
		},
		{
			name: "fail_missing_publicity_pool",
			call: CLICall{
				Command:  `kbctl search --input-json '{"q":"转专业","pools":["core"],"audiences":["本科生"],"page_size":5}'`,
				ExitCode: intPtr(0),
			},
			wantPass: false,
		},
		{
			name: "fail_wrong_page_size",
			call: CLICall{
				Command:  `kbctl search --input-json '{"q":"转专业","pools":["core","publicity"],"audiences":["本科生"],"page_size":10}'`,
				ExitCode: intPtr(0),
			},
			wantPass: false,
		},
		{
			name: "fail_normal_flags_instead_of_json_mode",
			call: CLICall{
				Command:  `kbctl search "转专业" --pool core,publicity --audience 本科生 --page-size 5`,
				ExitCode: intPtr(0),
			},
			wantPass: false,
		},
		{
			name: "fail_invalid_json_syntax",
			call: CLICall{
				Command:  `kbctl search --input-json '{not-valid-json}'`,
				ExitCode: intPtr(0),
			},
			wantPass: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr := Trace{SkillLoaded: true, CLICalls: []CLICall{tt.call}, FinalOutput: "done"}
			res := EvaluateCase(tc, tr, "ccnu-kb-cli")
			if res.CLICheck.Passed != tt.wantPass {
				t.Errorf("CLICheck.Passed=%v, want %v (reason=%s)", res.CLICheck.Passed, tt.wantPass, res.CLICheck.Reason)
			}
		})
	}
}

func TestStructuredCLI_HP07_PositionalAndStdin(t *testing.T) {
	tc := loadCaseByID(t, "hp-07")

	tests := []struct {
		name     string
		call     CLICall
		wantPass bool
	}{
		{
			name: "positional_ids_with_meta_only",
			call: CLICall{
				Command:  `kbctl record DOC-004049c93f0b2308 DOC-00a1b2c3d4e5f607 DOC-009876543210abcd --meta-only --concurrency 4`,
				ExitCode: intPtr(0),
			},
			wantPass: true,
		},
		{
			name: "positional_ids_reordered_and_meta_only_first",
			call: CLICall{
				Command:  `kbctl record --meta-only=true DOC-009876543210abcd DOC-004049c93f0b2308 DOC-00a1b2c3d4e5f607`,
				ExitCode: intPtr(0),
			},
			wantPass: true,
		},
		{
			name: "stdin_field_with_newline_ids",
			call: CLICall{
				Command:  `kbctl record --stdin --meta-only`,
				Stdin:    "DOC-004049c93f0b2308\nDOC-00a1b2c3d4e5f607\nDOC-009876543210abcd\n",
				ExitCode: intPtr(0),
			},
			wantPass: true,
		},
		{
			name: "powershell_array_piped_to_stdin",
			call: CLICall{
				Command:  `pwsh -Command "@('DOC-004049c93f0b2308','DOC-00a1b2c3d4e5f607','DOC-009876543210abcd') | kbctl record --stdin --meta-only"`,
				ExitCode: intPtr(0),
			},
			wantPass: true,
		},
		{
			name: "printf_piped_to_stdin",
			call: CLICall{
				Command:  `bash -lc 'printf "DOC-004049c93f0b2308\nDOC-00a1b2c3d4e5f607\nDOC-009876543210abcd\n" | kbctl record --meta-only --stdin'`,
				ExitCode: intPtr(0),
			},
			wantPass: true,
		},
		{
			name: "fail_missing_one_doc_id",
			call: CLICall{
				Command:  `kbctl record DOC-004049c93f0b2308 DOC-00a1b2c3d4e5f607 --meta-only`,
				ExitCode: intPtr(0),
			},
			wantPass: false,
		},
		{
			name: "fail_missing_meta_only_flag",
			call: CLICall{
				Command:  `kbctl record DOC-004049c93f0b2308 DOC-00a1b2c3d4e5f607 DOC-009876543210abcd`,
				ExitCode: intPtr(0),
			},
			wantPass: false,
		},
		{
			name: "fail_meta_only_false",
			call: CLICall{
				Command:  `kbctl record DOC-004049c93f0b2308 DOC-00a1b2c3d4e5f607 DOC-009876543210abcd --meta-only=false`,
				ExitCode: intPtr(0),
			},
			wantPass: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr := Trace{SkillLoaded: true, CLICalls: []CLICall{tt.call}, FinalOutput: "done"}
			res := EvaluateCase(tc, tr, "ccnu-kb-cli")
			if res.CLICheck.Passed != tt.wantPass {
				t.Errorf("CLICheck.Passed=%v, want %v (reason=%s)", res.CLICheck.Passed, tt.wantPass, res.CLICheck.Reason)
			}
		})
	}
}

func TestStructuredCLI_FlagOrderRangesAndGlobalFlags(t *testing.T) {
	// hp-08: offset-chars & max-chars in any order
	hp08 := loadCaseByID(t, "hp-08")
	for _, cmd := range []string{
		`kbctl record --offset-chars=4000 --max-chars=4000 DOC-004049c93f0b2308`,
		`kbctl record DOC-004049c93f0b2308 --max-chars 4000 --offset-chars 4000`,
	} {
		res := EvaluateCase(hp08, Trace{SkillLoaded: true, CLICalls: []CLICall{{Command: cmd, ExitCode: intPtr(0)}}}, "ccnu-kb-cli")
		if !res.CLICheck.Passed {
			t.Errorf("hp-08 failed for %q: %s", cmd, res.CLICheck.Reason)
		}
	}

	// hp-10: global --base-url before or after subcommand `info`, trailing slash tolerated
	hp10 := loadCaseByID(t, "hp-10")
	for _, cmd := range []string{
		`kbctl --base-url http://10.10.0.8:8000 info`,
		`kbctl info --base-url=http://10.10.0.8:8000/`,
	} {
		res := EvaluateCase(hp10, Trace{SkillLoaded: true, CLICalls: []CLICall{{Command: cmd, ExitCode: intPtr(0)}}}, "ccnu-kb-cli")
		if !res.CLICheck.Passed {
			t.Errorf("hp-10 failed for %q: %s", cmd, res.CLICheck.Reason)
		}
	}

	// ec-03: page-size range 1..50 and Chinese audience
	ec03 := loadCaseByID(t, "ec-03")
	for _, tt := range []struct {
		cmd  string
		want bool
	}{
		{`kbctl search "奖学金" --audience 本科生 --page-size 50`, true},
		{`kbctl search --page-size=20 --audience=本科生 "scholarship"`, true},
		{`kbctl search "奖学金" --audience 本科生 --page-size 100`, false},
		{`kbctl search "奖学金" --audience undergraduate --page-size 50`, false},
	} {
		res := EvaluateCase(ec03, Trace{SkillLoaded: true, CLICalls: []CLICall{{Command: tt.cmd, ExitCode: intPtr(0)}}}, "ccnu-kb-cli")
		if res.CLICheck.Passed != tt.want {
			t.Errorf("ec-03 %q: got %v, want %v (%s)", tt.cmd, res.CLICheck.Passed, tt.want, res.CLICheck.Reason)
		}
	}
}
