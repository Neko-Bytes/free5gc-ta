import React from "react";
import { useState } from "react";
import { useNavigate } from "react-router-dom";

import axios from "../axios";

import Dashboard from "../Dashboard";

import {
  Button,
  Grid,
  InputAdornment,
  IconButton,
  TextField,
  Table,
  TableBody,
  TableCell,
  TableRow,
} from "@mui/material";
import Visibility from "@mui/icons-material/Visibility";
import VisibilityOff from "@mui/icons-material/VisibilityOff";

export interface Password {
  currentPassword?: string;
  password?: string;
  passwordConfirm?: string;
}

export default function ChangePassword() {
  const navigation = useNavigate();

  const [password, setPassword] = useState<Password>({});

  const [showPassword, setShowPassword] = useState(false);
  const handleClickShowPassword = () => setShowPassword(!showPassword);
  const handleMouseDownPassword = () => setShowPassword(!showPassword);

  const [showPasswordConfirm, setShowPasswordConfirm] = useState(false);
  const handleClickShowPasswordConfirm = () => setShowPasswordConfirm(!showPasswordConfirm);
  const handleMouseDownPasswordConfirm = () => setShowPasswordConfirm(!showPasswordConfirm);

  const onUpdate = () => {
    if (!password.currentPassword) {
      alert("Current password can't be empty");
      return;
    }
    if (password.password === undefined || password.password === "") {
      alert("Password can't be empty");
      return;
    }
    if (password.passwordConfirm === undefined || password.passwordConfirm === "") {
      alert("Password can't be empty");
      return;
    }
    if (password.password !== password.passwordConfirm) {
      alert("Password mismatch");
      return;
    }
    // The backend takes the user from the login token.
    const change = {
      currentPassword: password.currentPassword,
      encryptedPassword: password.password,
    };
    axios
      .post("/api/change-password", change)
      .then(() => {
        navigation("/");
      })
      .catch((err) => {
        alert(err.response?.data?.cause ?? err.message);
      });
  };

  const handleChangeCurrentPassword = (
    event: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>,
  ): void => {
    setPassword({ ...password, currentPassword: event.target.value });
  };

  const handleChangePassword = (
    event: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>,
  ): void => {
    setPassword({ ...password, password: event.target.value });
  };

  const handleChangePasswordConfirm = (
    event: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>,
  ): void => {
    setPassword({ ...password, passwordConfirm: event.target.value });
  };

  return (
    <Dashboard title="Change Password" refreshAction={() => {}}>
      <Table>
        <TableBody>
          <TableRow>
            <TableCell>
              <TextField
                label="Current Password"
                variant="outlined"
                required
                fullWidth
                type="password"
                autoComplete="current-password"
                onChange={handleChangeCurrentPassword}
              />
            </TableCell>
          </TableRow>
        </TableBody>
        <TableBody>
          <TableRow>
            <TableCell>
              <TextField
                label="New Password"
                variant="outlined"
                required
                fullWidth
                type={showPassword ? "text" : "password"}
                onChange={handleChangePassword}
                InputProps={{
                  endAdornment: (
                    <InputAdornment position="end">
                      <IconButton
                        aria-label="toggle password visibility"
                        onClick={handleClickShowPassword}
                        onMouseDown={handleMouseDownPassword}
                      >
                        {showPassword ? <Visibility /> : <VisibilityOff />}
                      </IconButton>
                    </InputAdornment>
                  ),
                }}
              />
            </TableCell>
          </TableRow>
        </TableBody>
        <TableBody>
          <TableRow>
            <TableCell>
              <TextField
                label="Confirm Password"
                variant="outlined"
                required
                fullWidth
                type={showPasswordConfirm ? "text" : "password"}
                onChange={handleChangePasswordConfirm}
                InputProps={{
                  endAdornment: (
                    <InputAdornment position="end">
                      <IconButton
                        aria-label="toggle password visibility"
                        onClick={handleClickShowPasswordConfirm}
                        onMouseDown={handleMouseDownPasswordConfirm}
                      >
                        {showPasswordConfirm ? <Visibility /> : <VisibilityOff />}
                      </IconButton>
                    </InputAdornment>
                  ),
                }}
              />
            </TableCell>
          </TableRow>
        </TableBody>
      </Table>
      <br />
      <Grid item xs={12}>
        <Button color="primary" variant="contained" onClick={onUpdate} sx={{ m: 1 }}>
          Update
        </Button>
      </Grid>
    </Dashboard>
  );
}
